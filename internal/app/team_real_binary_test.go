package app

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/modules/staff"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/tools"
)

const (
	teamGateAnswer = "Both parts are ready."
	teamGateAlpha  = "Alpha is blue."
	teamGateBeta   = "Beta is done."
)

// teamGateModel plays Aura and two workers. The first worker asks a question and
// uses the answer; the second finishes at once.
type teamGateModel struct {
	mu      sync.Mutex
	reports []string
	calls   []string
}

func (m *teamGateModel) serve(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		http.Error(w, "read", http.StatusBadRequest)
		return
	}
	var req struct {
		Stream   bool              `json:"stream"`
		Messages []json.RawMessage `json:"messages"`
		Tools    []any             `json:"tools"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || len(req.Messages) == 0 {
		http.Error(w, "json", http.StatusBadRequest)
		return
	}
	last := string(req.Messages[len(req.Messages)-1])
	var message struct {
		Role string `json:"role"`
	}
	if err := json.Unmarshal(req.Messages[len(req.Messages)-1], &message); err != nil {
		http.Error(w, "message", http.StatusBadRequest)
		return
	}
	role := message.Role
	all := string(raw)

	tool, args, text := "", "", "Team"
	switch {
	case len(req.Tools) == 0:
	case strings.Contains(all, "WORK-ALPHA") && strings.Contains(all, `"`+staff.AskCoordinatorToolName+`"`) && !strings.Contains(all, "Do both parts"):
		if role == "tool" {
			text = "Alpha is unknown."
			if strings.Contains(last, "blue") {
				text = teamGateAlpha
			}
		} else {
			tool, args = staff.AskCoordinatorToolName, `{"question":"Which color should Alpha be?"}`
		}
	case strings.Contains(all, "WORK-BETA") && !strings.Contains(all, "Do both parts"):
		text = teamGateBeta
	case role == "user" && strings.Contains(last, teamGateBeta):
		m.mu.Lock()
		m.reports = append(m.reports, last)
		m.mu.Unlock()
		text = teamGateAnswer
	case strings.Contains(last, "Do both parts"):
		tool, args = tools.OperationSearchToolName, `{"hydrate":["aura_staff_delegate"]}`
	case role == "tool" && !strings.Contains(all, "WORK-ALPHA"):
		tool, args = "aura_staff_delegate", `{"title":"Both parts","background":true,"tasks":[{"title":"Alpha","task":"WORK-ALPHA: choose the color."},{"title":"Beta","task":"WORK-BETA: finish it."}]}`
	case role == "tool":
		text = "I started both parts."
	}
	m.mu.Lock()
	m.calls = append(m.calls, role+": "+last[:min(len(last), 300)]+" => "+tool+" "+text)
	m.mu.Unlock()
	if !req.Stream {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"id":"c","object":"chat.completion","model":"scripted","choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`, text)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	if tool != "" {
		writeSSEToolCall(w, "call_"+tool, tool, args)
		return
	}
	writeSSETextReply(w, text)
}

func (m *teamGateModel) reported() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.reports...)
}

// The released program hands two tasks to workers, is restarted while one of them
// waits for the owner, and still gives exactly one answer. Its config file names a
// section that no longer exists.
func TestRealBinaryTeamWorkSurvivesARestartAndAnswersOnce(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the server build needs Linux: the filesystem adapters refuse other systems")
	}
	script := &teamGateModel{}
	llm := httptest.NewServer(http.HandlerFunc(script.serve))
	t.Cleanup(llm.Close)
	binPath := buildRealAuraBinaryForGate(t)
	home := t.TempDir()
	dataDir := filepath.Join(home, "data")
	listen := reserveLoopbackAddr(t)
	_, port, err := net.SplitHostPort(listen)
	if err != nil {
		t.Fatalf("SplitHostPort: %v", err)
	}
	configPath := filepath.Join(home, "aura.yaml")
	key, err := secret.ParseRef("env://AURA_TEAM_GATE_KEY")
	if err != nil {
		t.Fatalf("ParseRef: %v", err)
	}
	cfg := appconfig.Default()
	cfg.Storage.Path = dataDir
	cfg.Skills.Enabled = false
	cfg.Channels.App.Enabled = true
	cfg.Channels.App.ListenAddress = listen
	cfg.Channels.App.PublicBaseURL = "http://" + listen
	scripted := model.Definition{
		Protocol: model.ProtocolOpenAIChatCompat, Model: "scripted", BaseURL: llm.URL, APIKeyRef: key,
		Capabilities: model.Capabilities{Streaming: true, Tools: true, ContextTokens: 128000, Tokenizer: "o200k_base", EgressZone: model.EgressZoneLocal},
	}
	auxiliary := scripted
	auxiliary.Model = "scripted-small"
	cfg.Models.Definitions = map[string]model.Definition{"primary": scripted, "auxiliary": auxiliary}
	config, err := appconfig.Marshal(&cfg)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	config = append(config, "command_center:\n  enabled: true\n"...)
	if err := os.WriteFile(configPath, config, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	client := &http.Client{Timeout: 10 * time.Second}
	base := "http://" + listen
	const identity = "/v1/app/identity?nonce=0123456789abcdef0123456789abcdef"

	// The owner claims the new server first; the config file comes afterwards.
	stopSetup, setupOutput, setupExited, setupErr := startRealAuraSubprocess(t, binPath, isolatedZeroYAMLEnv(home, dataDir, map[string]string{
		"AURA_BOOTSTRAP_LISTEN": listen, "AURA_HEALTH_LISTEN": reserveLoopbackAddr(t),
	}))
	waitForHTTPStatus(t, client, http.MethodGet, base+identity, http.StatusOK, setupExited, setupErr, setupOutput)
	token := ""
	for deadline := time.Now().Add(10 * time.Second); token == "" && time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		token, _ = extractSetupTokenFromOutput(setupOutput(), "http://localhost:"+port+"/setup?token=")
	}
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	claim := doE2EJSON(t, client, http.MethodPost, base+"/v1/app/setup/claim", "", appchannel.SetupClaimRequest{
		SetupToken: token, DeviceName: "Team gate", Platform: appdevice.PlatformWeb,
		PublicKeyAlg: appdevice.KeyAlgEd25519, PublicKeyB64: base64.StdEncoding.EncodeToString(public),
	})
	var owner appchannel.SetupClaimResponse
	if err := json.Unmarshal(claim.Body, &owner); err != nil || owner.Credential == "" {
		t.Fatalf("claim = %d %s", claim.Status, claim.Body)
	}
	stopSetup()

	start := func() (stop func(), output func() string) {
		env := isolatedZeroYAMLEnv(home, dataDir, map[string]string{
			"AURA_CONFIG": configPath, "AURA_HEALTH_LISTEN": reserveLoopbackAddr(t), "AURA_TEAM_GATE_KEY": "scripted-model-key",
		})
		stop, output, exited, exitErr := startRealAuraSubprocess(t, binPath, env)
		waitForHTTPStatus(t, client, http.MethodGet, base+identity, http.StatusOK, exited, exitErr, output)
		if n := strings.Count(output(), "settings that no longer exist"); n != 1 {
			t.Fatalf("warnings about the removed section = %d, want 1\n%s", n, output())
		}
		return stop, output
	}
	stop, output := start()
	await := func(what string, check func() bool) {
		t.Helper()
		for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if check() {
				return
			}
		}
		script.mu.Lock()
		calls := strings.Join(script.calls, "\n")
		script.mu.Unlock()
		t.Fatalf("timed out waiting for %s\nmodel calls:\n%s\nserver:\n%s", what, calls, output())
	}

	get := func(path string, into any) int {
		t.Helper()
		resp := doE2EJSON(t, client, http.MethodGet, base+path, owner.Credential, nil)
		if resp.Status == http.StatusOK && into != nil {
			if err := json.Unmarshal(resp.Body, into); err != nil {
				t.Fatalf("decode %s: %v\n%s", path, err, resp.Body)
			}
		}
		return resp.Status
	}
	created := doE2EJSON(t, client, http.MethodPost, base+"/v1/app/sessions", owner.Credential, map[string]any{"agent_id": "main"})
	var chat struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	if err := json.Unmarshal(created.Body, &chat); err != nil || chat.Session.ID == "" {
		t.Fatalf("create chat = %d %s", created.Status, created.Body)
	}
	if sent := doE2EJSON(t, client, http.MethodPost, base+"/v1/app/sessions/"+chat.Session.ID+"/messages", owner.Credential, map[string]any{"text": "Do both parts."}); sent.Status != http.StatusAccepted {
		t.Fatalf("send = %d %s", sent.Status, sent.Body)
	}

	group := func() (found appchannel.TeamGroup) {
		var resp appchannel.TeamGroupsResponse
		get("/v1/app/team/groups?view=all&limit=10", &resp)
		if len(resp.Groups) > 1 {
			t.Fatalf("groups = %+v, want one", resp.Groups)
		}
		if len(resp.Groups) == 1 {
			found = resp.Groups[0]
		}
		return found
	}
	question := ""
	await("the worker's question and the other result", func() bool {
		g := group()
		if len(g.Tasks) != 2 || g.Tasks[0].Question == nil || g.Tasks[1].State != staff.TaskStateDone {
			return false
		}
		question = g.Tasks[0].Question.TokenID
		return true
	})

	stop()
	_, output = start()

	if g := group(); len(g.Tasks) != 2 || g.Tasks[0].Question == nil || g.Tasks[0].Question.TokenID != question {
		t.Fatalf("the question did not survive the restart: %+v", g)
	}
	if answered := doE2EJSON(t, client, http.MethodPost, base+"/v1/app/clarifications/"+question+"/answer", owner.Credential, map[string]any{"free_text": "blue"}); answered.Status != http.StatusOK {
		t.Fatalf("answer = %d %s", answered.Status, answered.Body)
	}
	await("the group to finish", func() bool { return group().State == staff.GroupStateDone })
	answers := func() int {
		resp := doE2EJSON(t, client, http.MethodGet, base+"/v1/app/sessions/"+chat.Session.ID+"/events?limit=200", owner.Credential, nil)
		return strings.Count(string(resp.Body), teamGateAnswer)
	}
	await("the answer in the chat", func() bool { return answers() > 0 })
	time.Sleep(2 * time.Second)
	reports := script.reported()
	if len(reports) != 1 || !strings.Contains(reports[0], teamGateAlpha) || !strings.Contains(reports[0], teamGateBeta) {
		t.Fatalf("Aura was told %d times, want once with both results: %v", len(reports), reports)
	}
	if n := answers(); n != 1 {
		t.Fatalf("answers in the chat = %d, want 1", n)
	}
}
