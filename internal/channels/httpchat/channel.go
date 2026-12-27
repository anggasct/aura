package httpchat

import (
	"log/slog"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/access"
	"github.com/anggasct/aura/internal/channels/kit/approval"
	cc "github.com/anggasct/aura/internal/platform/commandcenter"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/halt"
	"github.com/anggasct/aura/internal/platform/turn"
)

type Deps struct {
	Config                *Config
	Keys                  KeyStore
	Capabilities          CapabilityVerifier
	Sessions              SessionStore
	Replies               HandoffReplySource
	CommandCenter         cc.ControlService
	Team                  TeamService
	TeamKeepalive         time.Duration
	Personas              Personas
	Runtime               turn.AgentRuntime
	Access                access.Settings
	KeyBudgets            KeyBudgetChecker
	Approvals             *approval.OwnerRoute
	ApprovalCards         durable.ApprovalCardStore
	ApprovalResolver      durable.ApprovalResolver
	ClarificationStore    durable.ClarificationStore
	ClarificationResolver durable.ClarificationResolver
	MCP                   MCPHandler
	A2A                   A2AHandler
	A2ATokens             A2ATokenExchanger
	Speech                *SpeechDeps
	HaltGate              halt.Gate
	Location              *time.Location
	AnswerTexts           func(events []turn.Event) []string
	ShutdownGrace         time.Duration
	Logger                *slog.Logger
}

func New(deps *Deps) (*Server, error) {
	if deps == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "http chat deps must not be nil")
	}
	if deps.Config == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "http chat config must not be nil")
	}
	chat, err := NewChat(&ChatOptions{
		Runtime:            deps.Runtime,
		Sessions:           deps.Sessions,
		Personas:           deps.Personas,
		Budgets:            deps.Access.Budgets,
		KeyBudgets:         deps.KeyBudgets,
		Evals:              deps.Access.Evals,
		Handoffs:           deps.Access.Handoffs,
		HandoffMessages:    deps.Access.HandoffMessages,
		Bots:               deps.Access.Bots,
		Location:           deps.Location,
		Approvals:          deps.Approvals,
		Speech:             deps.Speech,
		Denied:             deps.Access.Denied,
		AnswerTexts:        deps.AnswerTexts,
		MaxHistoryMessages: deps.Config.MaxHistoryMessages,
		MaxHistoryBytes:    deps.Config.MaxHistoryBytes,
		KeepaliveInterval:  time.Duration(deps.Config.KeepaliveInterval),
		Logger:             deps.Logger,
	})
	if err != nil {
		return nil, err
	}
	replies, err := NewReplies(&RepliesOptions{
		Sessions: deps.Sessions,
		Handoffs: deps.Access.Handoffs,
		Replies:  deps.Replies,
		Logger:   deps.Logger,
	})
	if err != nil {
		return nil, err
	}
	var durableApprovals DurableApprovalsHandler
	if deps.ApprovalCards != nil && deps.ApprovalResolver != nil {
		da, err := NewDurableApprovals(&DurableApprovalsOptions{
			Store:        deps.ApprovalCards,
			Resolver:     deps.ApprovalResolver,
			MaxBodyBytes: deps.Config.MaxBodyBytes,
			Logger:       deps.Logger,
		})
		if err != nil {
			return nil, err
		}
		durableApprovals = da
	}
	handler, err := NewHandler(&Options{
		Keys:                  deps.Keys,
		Capabilities:          deps.Capabilities,
		Chat:                  chat,
		Replies:               replies,
		DurableApprovals:      durableApprovals,
		ClarificationStore:    deps.ClarificationStore,
		ClarificationResolver: deps.ClarificationResolver,
		CommandCenter:         deps.CommandCenter,
		Team:                  deps.Team,
		TeamKeepalive:         deps.TeamKeepalive,
		MCP:                   deps.MCP,
		A2A:                   deps.A2A,
		A2ATokens:             deps.A2ATokens,
		HaltGate:              deps.HaltGate,
		MaxBodyBytes:          deps.Config.MaxBodyBytes,
		RequestsPerMinute:     deps.Config.RequestsPerMinute,
		MaxConcurrentPerKey:   deps.Config.MaxConcurrentPerKey,
		Logger:                deps.Logger,
	})
	if err != nil {
		return nil, err
	}
	return NewServer(handler, deps.Config.ListenAddress, deps.ShutdownGrace, deps.Logger)
}
