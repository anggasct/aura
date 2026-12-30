package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/eval/delegation"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	auratools "github.com/anggasct/aura/internal/platform/tools"
)

const (
	delegationEvalMarker = "AURA-EVAL-REQUEST"
	delegateToolName     = "aura_staff_delegate"
	delegationEvalSteps  = 6
)

// delegationTemplate is what a server sends for one turn: the first request, and
// what the model gets back when it searches for the delegate operation.
type delegationTemplate struct {
	request *llm.LLMRequest
	found   []*llm.Tool
	result  string
}

// TestDelegationEval measures the choice with the configured model. It costs
// money, so it only runs when `make eval-delegation` names a config file.
func TestDelegationEval(t *testing.T) {
	configPath := os.Getenv("AURA_EVAL_DELEGATION_CONFIG")
	if configPath == "" {
		t.Skip("set AURA_EVAL_DELEGATION_CONFIG to run the evaluation against a real model")
	}
	loaded, err := appconfig.Load(configPath)
	if err != nil {
		t.Fatalf("load %s: %v", configPath, err)
	}
	models, err := model.NewRegistry(t.Context(), &model.RegistryOptions{
		Logger: slog.New(slog.DiscardHandler), Models: loaded.Config.Models, Routes: loaded.Config.ModelRoutes,
	})
	if err != nil {
		t.Fatalf("models: %v", err)
	}
	primary, err := models.LLM(t.Context(), "primary")
	if err != nil {
		t.Fatalf("primary model: %v", err)
	}
	set := loadDelegationCases(t)
	// A few cases first show that the model answers before the whole set is paid for.
	if only := os.Getenv("AURA_EVAL_DELEGATION_ONLY"); only != "" {
		wanted := strings.Split(only, ",")
		set.Cases = slices.DeleteFunc(set.Cases, func(c delegation.Case) bool { return !slices.Contains(wanted, c.ID) })
		if len(set.Cases) != len(wanted) {
			t.Fatalf("AURA_EVAL_DELEGATION_ONLY = %q names %d known cases, want %d", only, len(set.Cases), len(wanted))
		}
	}
	// Cases that hand work over use the search step too, so a model or wire
	// problem shows in the first minute.
	slices.SortStableFunc(set.Cases, func(a, b delegation.Case) int {
		switch {
		case a.Delegate == b.Delegate:
			return 0
		case a.Delegate:
			return -1
		default:
			return 1
		}
	})
	templates := map[int]*delegationTemplate{}
	for _, count := range []int{0, 3, 10} {
		t.Run(fmt.Sprintf("capture_%d_personas", count), func(t *testing.T) {
			templates[count] = captureDelegationRequest(t, set.Personas[:count])
		})
	}
	report, err := delegation.Run(t.Context(), set.Cases, func(ctx context.Context, c delegation.Case) (delegation.Decision, error) {
		decision, err := askForDelegation(ctx, primary, templates[c.OwnPersonas], c.Request)
		// A busy provider must not throw away the runs already paid for.
		for wait := 30 * time.Second; err != nil && wait <= 4*time.Minute && ctx.Err() == nil; wait *= 2 {
			t.Logf("%s: %v; trying again in %s", c.ID, err, wait)
			select {
			case <-ctx.Done():
			case <-time.After(wait):
				decision, err = askForDelegation(ctx, primary, templates[c.OwnPersonas], c.Request)
			}
		}
		if err == nil {
			t.Logf("%s: %+v", c.ID, decision.Tasks)
		}
		return decision, err
	})
	var out bytes.Buffer
	_, _ = fmt.Fprintf(&out, "# Delegation evaluation\n\nModel: %s. Cases: %d, %d runs each.\n\n", loaded.Config.Models.Definitions["primary"].Model, len(set.Cases), delegation.RunsPerCase)
	if err != nil {
		_, _ = fmt.Fprintf(&out, "**Stopped early, the numbers are partial:** %v\n\n", err)
	}
	if werr := report.Write(&out); werr != nil {
		t.Fatalf("report: %v", werr)
	}
	t.Log("\n" + out.String())
	// The file is written for a stopped run too: those answers were paid for.
	if path := os.Getenv("AURA_EVAL_DELEGATION_REPORT"); path != "" {
		if werr := os.WriteFile(path, out.Bytes(), 0o600); werr != nil {
			t.Fatalf("write report: %v", werr)
		}
	}
	if err != nil {
		t.Fatalf("evaluation stopped: %v", err)
	}
	if err := report.Err(); err != nil {
		t.Error(err)
	}
}

func TestDelegationEvalAsksWithTheServersOwnPrompt(t *testing.T) {
	set := loadDelegationCases(t)
	template := captureDelegationRequest(t, set.Personas[:3])

	declares := func(tools []*llm.Tool) bool {
		for _, tool := range tools {
			for _, declaration := range tool.FunctionDeclarations {
				if declaration.Name == delegateToolName {
					return true
				}
			}
		}
		return false
	}
	if !declares(template.found) {
		t.Fatalf("searching for the delegate operation does not declare %s", delegateToolName)
	}
	text, err := json.Marshal(template.request)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, want := range []string{"general (General)", set.Personas[0].UseWhen, delegationEvalMarker} {
		if !strings.Contains(string(text), want) {
			t.Errorf("the captured request lacks %q", want)
		}
	}

	scripted := &scriptedDelegator{calls: []*llm.FunctionCall{
		{ID: "0", Name: "read_file", Args: map[string]any{"path": "a"}},
		{ID: "1", Name: auratools.OperationSearchToolName, Args: map[string]any{"query": "delegate"}},
		{ID: "2", Name: delegateToolName, Args: map[string]any{"tasks": []any{
			map[string]any{"task": "goal", "agent_id": "writer", "access": "write", "done_when": "saved"},
			map[string]any{"task": "other"},
		}}},
	}}
	decision, err := askForDelegation(t.Context(), scripted, template, "Write the newsletter.")
	if err != nil {
		t.Fatalf("askForDelegation: %v", err)
	}
	want := []delegation.Task{{Persona: "writer", Access: "write", Goal: "goal", DoneWhen: "saved"}, {Access: "read", Goal: "other"}}
	if !slices.Equal(decision.Tasks, want) {
		t.Fatalf("tasks = %+v, want %+v", decision.Tasks, want)
	}
	if !strings.Contains(scripted.seen, "Write the newsletter.") || strings.Contains(scripted.seen, delegationEvalMarker) {
		t.Errorf("the model was not asked with the case's request")
	}
	own, err := askForDelegation(t.Context(), &scriptedDelegator{}, template, "Say hi.")
	if err != nil || own.Delegated() {
		t.Fatalf("a plain answer = %+v, %v; want own work", own, err)
	}
}

type scriptedDelegator struct {
	calls []*llm.FunctionCall
	seen  string
}

func (s *scriptedDelegator) Name() string { return "scripted" }

func (s *scriptedDelegator) GenerateContent(_ context.Context, req *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	data, err := json.Marshal(req)
	s.seen = string(data)
	part := &llm.Part{Text: "done"}
	if len(s.calls) > 0 {
		part = &llm.Part{FunctionCall: s.calls[0]}
		s.calls = s.calls[1:]
	}
	return func(yield func(*llm.LLMResponse, error) bool) {
		yield(&llm.LLMResponse{Content: &llm.Content{Role: llm.RoleModel, Parts: []*llm.Part{part}}}, err)
	}
}

func loadDelegationCases(t *testing.T) delegation.Set {
	t.Helper()
	file, err := os.Open("../../testdata/delegation/cases.yaml")
	if err != nil {
		t.Fatalf("open cases: %v", err)
	}
	defer func() { _ = file.Close() }()
	set, err := delegation.Load(file)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return set
}

// askForDelegation plays the start of one turn. Every tool answers without doing
// anything; the first delegation is the decision.
func askForDelegation(ctx context.Context, m llm.LLM, template *delegationTemplate, request string) (delegation.Decision, error) {
	if template == nil {
		return delegation.Decision{}, errors.New("no captured request")
	}
	data, err := json.Marshal(template.request.Contents)
	if err != nil {
		return delegation.Decision{}, err
	}
	quoted, err := json.Marshal(request)
	if err != nil {
		return delegation.Decision{}, err
	}
	var contents []*llm.Content
	if err := json.Unmarshal(bytes.ReplaceAll(data, []byte(delegationEvalMarker), quoted[1:len(quoted)-1]), &contents); err != nil {
		return delegation.Decision{}, err
	}
	config := *template.request.Config
	for range delegationEvalSteps {
		var parts []*llm.Part
		for response, err := range m.GenerateContent(ctx, &llm.LLMRequest{Contents: contents, Config: &config}, false) {
			if err != nil {
				return delegation.Decision{}, err
			}
			if response.ErrorCode != "" {
				return delegation.Decision{}, fmt.Errorf("model error %s: %s", response.ErrorCode, response.ErrorMessage)
			}
			if response.Content != nil && !response.Partial {
				parts = append(parts, response.Content.Parts...)
			}
		}
		var results []*llm.Part
		var handed delegation.Decision
		for _, part := range parts {
			call := part.FunctionCall
			if call == nil {
				continue
			}
			if call.Name == delegateToolName {
				// Parallel work may arrive as several calls.
				decision, err := delegationFromArgs(call.Args)
				if err != nil {
					return delegation.Decision{}, err
				}
				handed.Tasks = append(handed.Tasks, decision.Tasks...)
				continue
			}
			output := "ok"
			if call.Name == auratools.OperationSearchToolName {
				output, config.Tools = template.result, template.found
			}
			results = append(results, &llm.Part{FunctionResponse: &llm.FunctionResponse{ID: call.ID, Name: call.Name, Response: map[string]any{"output": output}}})
		}
		if handed.Delegated() {
			return handed, nil
		}
		if len(results) == 0 {
			break
		}
		contents = append(contents, &llm.Content{Role: llm.RoleModel, Parts: parts}, &llm.Content{Role: llm.RoleUser, Parts: results})
	}
	return delegation.Decision{}, nil
}

func delegationFromArgs(args map[string]any) (delegation.Decision, error) {
	type order struct {
		Task     string `json:"task"`
		AgentID  string `json:"agent_id"`
		Access   string `json:"access"`
		DoneWhen string `json:"done_when"`
	}
	var call struct {
		order
		Tasks json.RawMessage `json:"tasks"`
	}
	data, err := json.Marshal(args)
	if err != nil {
		return delegation.Decision{}, err
	}
	// A call the server would refuse still counts as handing over.
	if readable := json.Unmarshal(data, &call) == nil; !readable {
		return delegation.Decision{Tasks: []delegation.Task{{}}}, nil
	}
	orders := []order{call.order}
	if len(call.Tasks) > 0 {
		raw := call.Tasks
		var text string
		if json.Unmarshal(raw, &text) == nil {
			raw = json.RawMessage(text)
		}
		var many []order
		if json.Unmarshal(raw, &many) == nil && len(many) > 0 {
			orders = many
		}
	}
	var decision delegation.Decision
	for _, o := range orders {
		access := o.Access
		if access == "" {
			access = delegation.AccessRead
		}
		decision.Tasks = append(decision.Tasks, delegation.Task{Persona: o.AgentID, Access: access, Goal: o.Task, DoneWhen: o.DoneWhen})
	}
	return decision, nil
}

// captureDelegationRequest runs one turn on a real server and keeps what the
// server sent to the model: the prompt, the persona list and the tools. The
// stand-in model searches for the delegate operation once, so the second request
// carries what a search answers with.
func captureDelegationRequest(t *testing.T, personas []delegation.Persona) *delegationTemplate {
	t.Helper()
	restoreDefaultLogger(t)
	t.Setenv("AURA_TEST_MODEL_KEY", "test-key")

	var mu sync.Mutex
	var captured [][]byte
	chat := &agentChatServer{log: &agentModelLog{}, steps: []agentScriptStep{
		{call: &llm.FunctionCall{Name: auratools.OperationSearchToolName, Args: map[string]any{"query": "delegate work to a staff specialist"}}},
	}}
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, stubRequestLimit))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if !bytes.Contains(body, []byte(delegationEvalMarker)) {
			(&agentChatServer{log: &agentModelLog{}}).answer(w, bytes.Contains(body, []byte(`"stream":true`)), 0, agentScriptStep{text: "ok"})
			return
		}
		mu.Lock()
		captured = append(captured, body)
		mu.Unlock()
		r.Body = io.NopCloser(bytes.NewReader(body))
		chat.serve(w, r)
	}))
	t.Cleanup(stub.Close)

	definitions := make([]map[string]any, 0, len(personas))
	for _, persona := range personas {
		definitions = append(definitions, map[string]any{
			"id": persona.ID, "name": persona.Name, "description": persona.UseWhen, "use_when": persona.UseWhen,
			"instructions": "Do the work you are given.",
		})
	}
	extra := "channels:\n  http:\n    enabled: true\n    listen_address: 127.0.0.1:8282\nchildren:\n  enabled: true\n"
	if len(definitions) > 0 {
		agents, err := yaml.Marshal(map[string]any{"agents": map[string]any{"definitions": definitions}})
		if err != nil {
			t.Fatalf("personas: %v", err)
		}
		extra += string(agents)
	}
	path := writeCompositionConfig(t, stubModelsYAML(stub.URL), extra)
	seedConfiguredStorage(t, path)
	key := createOwnerAPIKey(t, path)
	result := loadCompositionConfig(t, path)
	result.CapabilityReport = capabilitytest.Report(t, "workspace-read", "workspace-write", "public-web")
	srv := &compositionServer{app: buildApp(t, serverCompositionOptions(result, &syncBuffer{}))}
	t.Cleanup(func() {
		if srv.ran != nil {
			srv.cancel()
			<-srv.ran
		}
		_ = srv.app.Close(context.Background())
	})
	srv.run(t)
	addr := awaitBoundAddr(t, srv.app.httpChat)
	awaitChatListener(t, addr)
	postDelegationTurn(t, addr, key)

	mu.Lock()
	defer mu.Unlock()
	if len(captured) < 2 {
		t.Fatalf("the server sent %d model requests for the turn, want the question and the search answer (principal %s)", len(captured), principal.OwnerID)
	}
	first, _ := requestFromChat(t, captured[0])
	second, searched := requestFromChat(t, captured[1])
	return &delegationTemplate{request: first, found: second.Config.Tools, result: searched}
}

func postDelegationTurn(t *testing.T, addr, key string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), compositionServerWait)
	defer cancel()
	body := strings.NewReader(`{"messages":[{"role":"user","content":"` + delegationEvalMarker + `"}]}`)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/v1/chat/completions", body)
	if err != nil {
		t.Fatalf("chat request: %v", err)
	}
	request.Header.Set("Authorization", "Bearer "+key)
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("POST /v1/chat/completions: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(io.LimitReader(response.Body, stubRequestLimit))
		t.Fatalf("chat status = %d: %s", response.StatusCode, data)
	}
}

// requestFromChat turns the captured chat completion into a request any
// configured model accepts, and returns the last tool result it carries.
func requestFromChat(t *testing.T, body []byte) (request *llm.LLMRequest, result string) {
	t.Helper()
	var chat struct {
		Messages []struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"messages"`
		Tools []struct {
			Function struct {
				Name        string         `json:"name"`
				Description string         `json:"description"`
				Parameters  map[string]any `json:"parameters"`
			} `json:"function"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(body, &chat); err != nil {
		t.Fatalf("decode the captured request: %v", err)
	}
	request = &llm.LLMRequest{Config: &llm.GenerateContentConfig{}}
	var system []string
	for _, message := range chat.Messages {
		text, ok := message.Content.(string)
		if parts, many := message.Content.([]any); !ok && many {
			var joined []string
			for _, part := range parts {
				if object, is := part.(map[string]any); is {
					if value, has := object["text"].(string); has {
						joined = append(joined, value)
					}
				}
			}
			text = strings.Join(joined, "\n")
		}
		switch message.Role {
		case "system", "developer":
			system = append(system, text)
		case "tool":
			result = text
		case "assistant":
			request.Contents = append(request.Contents, llm.NewContentFromText(text, llm.RoleModel))
		default:
			request.Contents = append(request.Contents, llm.NewContentFromText(text, llm.RoleUser))
		}
	}
	if len(system) > 0 {
		request.Config.SystemInstruction = llm.NewContentFromText(strings.Join(system, "\n\n"), llm.RoleUser)
	}
	tool := &llm.Tool{}
	for _, declared := range chat.Tools {
		tool.FunctionDeclarations = append(tool.FunctionDeclarations, &llm.FunctionDeclaration{
			Name: declared.Function.Name, Description: declared.Function.Description, ParametersJsonSchema: declared.Function.Parameters,
		})
	}
	request.Config.Tools = []*llm.Tool{tool}
	return request, result
}
