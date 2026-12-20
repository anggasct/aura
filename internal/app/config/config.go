package config

import (
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/channels/discord"
	"github.com/anggasct/aura/internal/channels/email"
	"github.com/anggasct/aura/internal/channels/httpchat"
	"github.com/anggasct/aura/internal/channels/matrix"
	"github.com/anggasct/aura/internal/channels/slack"
	"github.com/anggasct/aura/internal/channels/telegram"
	"github.com/anggasct/aura/internal/channels/terminal"
	"github.com/anggasct/aura/internal/modules/ambient"
	"github.com/anggasct/aura/internal/modules/archive"
	"github.com/anggasct/aura/internal/modules/broadcast"
	"github.com/anggasct/aura/internal/modules/browser"
	"github.com/anggasct/aura/internal/modules/canvas"
	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/modules/codeexec"
	"github.com/anggasct/aura/internal/modules/codemode"
	"github.com/anggasct/aura/internal/modules/commandcenter"
	"github.com/anggasct/aura/internal/modules/compaction"
	"github.com/anggasct/aura/internal/modules/constitution"
	"github.com/anggasct/aura/internal/modules/desktop"
	"github.com/anggasct/aura/internal/modules/federation"
	"github.com/anggasct/aura/internal/modules/gitsync"
	"github.com/anggasct/aura/internal/modules/goals"
	"github.com/anggasct/aura/internal/modules/knowledge"
	"github.com/anggasct/aura/internal/modules/limitation"
	"github.com/anggasct/aura/internal/modules/lsptools"
	"github.com/anggasct/aura/internal/modules/mcp"
	mcpserver "github.com/anggasct/aura/internal/modules/mcp/server"
	"github.com/anggasct/aura/internal/modules/meetings"
	"github.com/anggasct/aura/internal/modules/memory"
	"github.com/anggasct/aura/internal/modules/mesh"
	"github.com/anggasct/aura/internal/modules/nodes"
	"github.com/anggasct/aura/internal/modules/plan"
	"github.com/anggasct/aura/internal/modules/plugin"
	"github.com/anggasct/aura/internal/modules/proactive"
	"github.com/anggasct/aura/internal/modules/profile"
	"github.com/anggasct/aura/internal/modules/purchases"
	"github.com/anggasct/aura/internal/modules/reviewer"
	"github.com/anggasct/aura/internal/modules/schedule"
	"github.com/anggasct/aura/internal/modules/selfimprove"
	"github.com/anggasct/aura/internal/modules/skills"
	"github.com/anggasct/aura/internal/modules/smarthome"
	"github.com/anggasct/aura/internal/modules/staff"
	"github.com/anggasct/aura/internal/modules/talk"
	"github.com/anggasct/aura/internal/modules/telephony"
	"github.com/anggasct/aura/internal/modules/workflow"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/delegation"
	"github.com/anggasct/aura/internal/platform/diagnostics"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/hooks"
	"github.com/anggasct/aura/internal/platform/imagegen"
	"github.com/anggasct/aura/internal/platform/logging"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/privacy"
	"github.com/anggasct/aura/internal/platform/registry"
	"github.com/anggasct/aura/internal/platform/resilience"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/server"
	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/telemetry"
	runtimeengine "github.com/anggasct/aura/internal/platform/turn/engine"
	turnops "github.com/anggasct/aura/internal/platform/turn/ops"
	"github.com/anggasct/aura/internal/platform/usage"
	"github.com/anggasct/aura/internal/platform/vision"
	platformwebhook "github.com/anggasct/aura/internal/platform/webhook"
)

type Channels struct {
	Discord  discord.Config    `json:"discord"`
	Telegram telegram.Config   `json:"telegram"`
	Slack    slack.Config      `json:"slack"`
	Email    email.Config      `json:"email"`
	HTTP     httpchat.Config   `json:"http"`
	App      appchannel.Config `json:"app"`
	Matrix   matrix.Config     `json:"matrix"`
}

const (
	ConfigModeUI           = "ui"
	ConfigModeGitOpsLocked = "gitops_locked"
)

type Config struct {
	Version         int                         `json:"version"`
	ConfigMode      string                      `json:"config_mode,omitempty"`
	MasterKeyRef    secret.Ref                  `json:"master_key_ref,omitzero"`
	BootstrapListen string                      `json:"bootstrap_listen,omitempty"`
	Runtime         runtimeengine.Config        `json:"runtime"`
	Replay          turnops.Config              `json:"replay"`
	Capabilities    capability.Config           `json:"capabilities"`
	Delegation      delegation.Config           `json:"delegation"`
	Security        security.Config             `json:"security"`
	Hooks           hooks.Config                `json:"hooks"`
	Plan            plan.Config                 `json:"plan"`
	Tools           *Tools                      `json:"tools,omitempty"`
	Agents          *auraagent.Config           `json:"agents,omitempty"`
	Workflows       *workflow.Config            `json:"workflows,omitempty"`
	MCP             *mcp.Config                 `json:"mcp,omitempty"`
	MCPServer       mcpserver.Config            `json:"mcp_server"`
	Federation      federation.Config           `json:"federation"`
	Plugins         *plugin.Config              `json:"plugins,omitempty"`
	Registry        *registry.Config            `json:"registry,omitempty"`
	Server          server.Config               `json:"server"`
	Logging         logging.Config              `json:"logging"`
	Models          model.Config                `json:"models"`
	ModelRoutes     map[string]model.ModelRoute `json:"model_routes,omitempty"`
	Privacy         privacy.Config              `json:"privacy"`
	Storage         storage.Config              `json:"storage"`
	Archive         archive.Config              `json:"archive"`
	Mesh            mesh.Config                 `json:"mesh"`
	Constitution    constitution.Config         `json:"constitution"`
	Telemetry       telemetry.Config            `json:"telemetry"`
	Usage           usage.Config                `json:"usage"`
	Health          health.Config               `json:"health"`
	Diagnostics     diagnostics.Config          `json:"diagnostics"`
	Terminal        terminal.Config             `json:"terminal"`
	Webhook         platformwebhook.Config      `json:"webhook"`
	Broadcast       broadcast.Config            `json:"broadcast"`
	Scheduler       schedule.Config             `json:"scheduler"`
	Proactive       proactive.Config            `json:"proactive"`
	SmartHome       smarthome.Config            `json:"smarthome"`
	Purchases       purchases.Config            `json:"purchases"`
	Ambient         ambient.Config              `json:"ambient"`
	Canvas          canvas.Config               `json:"canvas"`
	Goals           goals.Config                `json:"goals"`
	Nodes           nodes.Config                `json:"nodes"`
	Memory          memory.Config               `json:"memory"`
	Skills          *skills.Config              `json:"skills,omitempty"`
	Context         *compaction.Config          `json:"context,omitempty"`
	Profile         *profile.Config             `json:"profile,omitempty"`
	Owner           *principal.Owner            `json:"owner,omitempty"`
	Children        *child.Config               `json:"children,omitempty"`
	CommandCenter   *commandcenter.Config       `json:"command_center,omitempty"`
	Staff           *staff.Config               `json:"staff,omitempty"`
	Access          *principal.Config           `json:"access,omitempty"`
	Sync            *gitsync.Config             `json:"sync,omitempty"`
	Vision          *vision.Config              `json:"vision,omitempty"`
	ImageGeneration imagegen.Config             `json:"image_generation"`
	Speech          speech.Config               `json:"speech"`
	Talk            talk.Config                 `json:"talk"`
	Telephony       telephony.Config            `json:"telephony"`
	Meetings        meetings.Config             `json:"meetings"`
	Knowledge       *knowledge.Config           `json:"knowledge,omitempty"`
	Limitations     *limitation.Config          `json:"limitations,omitempty"`
	SelfImprovement *selfimprove.Config         `json:"self_improvement,omitempty"`
	Reviewer        reviewer.Config             `json:"reviewer"`
	Resilience      *resilience.Config          `json:"resilience,omitempty"`
	Interpreter     codeexec.Config             `json:"interpreter"`
	Browser         browser.Config              `json:"browser"`
	Desktop         desktop.Config              `json:"desktop"`
	LSP             lsptools.Config             `json:"lsp"`
	CodeMode        *codemode.Config            `json:"code_mode,omitempty"`
	Channels        Channels                    `json:"channels"`
	Bindings        auraagent.Bindings          `json:"bindings,omitempty"`
}

func Default() Config {
	defaultAgents := auraagent.Default()
	defaultAccess := principal.Default()
	defaultVision := vision.Default()
	defaultSkills := skills.Default()
	defaultContext := compaction.Default()
	defaultProfile := profile.Default()
	defaultWorkflows := workflow.Default()
	defaultResilience := resilience.Default()
	defaultSelfImprovement := selfimprove.Default()
	return Config{
		Version:      1,
		Runtime:      runtimeengine.Default(),
		Replay:       turnops.DefaultConfig(),
		Capabilities: capability.Default(),
		Delegation:   delegation.Default(),
		Security:     security.Default(),
		Hooks:        hooks.Default(),
		Plan:         plan.Default(),
		Agents:       &defaultAgents,
		Workflows:    &defaultWorkflows,
		MCPServer:    mcpserver.Default(),
		Federation:   federation.Default(),
		Tools:        DefaultTools(),
		Registry:     registry.Default(),
		Server:       server.Default(),
		Logging:      logging.Default(),
		Models:       model.Default(),
		Privacy:      privacy.Default(),
		Storage:      storage.Default(),
		Archive:      archive.Default(),
		Mesh:         mesh.Default(),
		Constitution: constitution.Default(),
		Telemetry:    telemetry.Default(),
		Usage:        usage.Default(),
		Health:       health.Default(),
		Diagnostics:  diagnostics.Default(),
		Terminal:     terminal.Default(),
		Webhook:      platformwebhook.Default(),
		Channels: Channels{
			Discord:  discord.Default(),
			Telegram: telegram.Default(),
			Slack:    slack.Default(),
			Email:    email.Default(),
			HTTP:     httpchat.Default(),
			App:      appchannel.Default(),
			Matrix:   matrix.Default(),
		},
		Broadcast:       broadcast.Default(),
		Scheduler:       schedule.Default(),
		Proactive:       proactive.Default(),
		SmartHome:       smarthome.Default(),
		Purchases:       purchases.Default(),
		Ambient:         ambient.Default(),
		Canvas:          canvas.DefaultConfig(),
		Goals:           goals.Default(),
		Nodes:           nodes.Default(),
		Memory:          memory.Default(),
		Interpreter:     codeexec.Default(),
		Browser:         browser.Default(),
		Desktop:         desktop.Default(),
		LSP:             lsptools.Default(),
		CodeMode:        codemode.Default(),
		Skills:          &defaultSkills,
		Sync:            gitsync.Default(),
		Vision:          &defaultVision,
		ImageGeneration: imagegen.Default(),
		Speech:          speech.Default(),
		Talk:            talk.Default(),
		Telephony:       telephony.Default(),
		Meetings:        meetings.Default(),
		Context:         &defaultContext,
		Profile:         &defaultProfile,
		Children:        child.Default(),
		CommandCenter:   commandcenter.Default(),
		Staff:           staff.Default(),
		Access:          &defaultAccess,
		Limitations:     limitation.Default(),
		SelfImprovement: &defaultSelfImprovement,
		Reviewer:        reviewer.Default(),
		Resilience:      &defaultResilience,
	}
}
