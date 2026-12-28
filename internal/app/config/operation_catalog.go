package config

import (
	"github.com/anggasct/aura/internal/modules/attachments"
	"github.com/anggasct/aura/internal/modules/avatar"
	"github.com/anggasct/aura/internal/modules/broadcast"
	"github.com/anggasct/aura/internal/modules/browser"
	"github.com/anggasct/aura/internal/modules/canvas"
	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/modules/codeexec"
	"github.com/anggasct/aura/internal/modules/commandcenter"
	"github.com/anggasct/aura/internal/modules/desktop"
	"github.com/anggasct/aura/internal/modules/devices"
	capabilityeval "github.com/anggasct/aura/internal/modules/eval/capability"
	personaeval "github.com/anggasct/aura/internal/modules/eval/persona"
	"github.com/anggasct/aura/internal/modules/federation"
	"github.com/anggasct/aura/internal/modules/gitsync"
	"github.com/anggasct/aura/internal/modules/goals"
	"github.com/anggasct/aura/internal/modules/handoff"
	imagegenmod "github.com/anggasct/aura/internal/modules/imagegen"
	"github.com/anggasct/aura/internal/modules/knowledge"
	"github.com/anggasct/aura/internal/modules/limitation"
	"github.com/anggasct/aura/internal/modules/mcp"
	"github.com/anggasct/aura/internal/modules/memory"
	"github.com/anggasct/aura/internal/modules/plan"
	"github.com/anggasct/aura/internal/modules/plugin"
	"github.com/anggasct/aura/internal/modules/proactive"
	"github.com/anggasct/aura/internal/modules/profile"
	"github.com/anggasct/aura/internal/modules/schedule"
	"github.com/anggasct/aura/internal/modules/selfimprove"
	"github.com/anggasct/aura/internal/modules/shellexec"
	"github.com/anggasct/aura/internal/modules/skills"
	"github.com/anggasct/aura/internal/modules/staff"
	"github.com/anggasct/aura/internal/modules/talk"
	"github.com/anggasct/aura/internal/modules/telephony"
	"github.com/anggasct/aura/internal/modules/voice"
	"github.com/anggasct/aura/internal/modules/workflow"
	agentops "github.com/anggasct/aura/internal/platform/agent/ops"
	"github.com/anggasct/aura/internal/platform/delegation"
	durableops "github.com/anggasct/aura/internal/platform/durable/ops"
	effectops "github.com/anggasct/aura/internal/platform/effect/ops"
	"github.com/anggasct/aura/internal/platform/halt"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/operation"
	principalops "github.com/anggasct/aura/internal/platform/principal/ops"
	"github.com/anggasct/aura/internal/platform/privacy"
	securityops "github.com/anggasct/aura/internal/platform/security/ops"
	storageops "github.com/anggasct/aura/internal/platform/storage/ops"
	turnops "github.com/anggasct/aura/internal/platform/turn/ops"
	"github.com/anggasct/aura/internal/platform/usage"
	workspaceops "github.com/anggasct/aura/internal/platform/workspace/ops"
)

func OperationDescriptors() map[string]operation.Descriptor {
	catalogs := []operation.Catalog{
		agentops.AgentsCatalog(),
		principalops.APIKeyCatalog(),
		durableops.Catalog(),
		attachments.Catalog(),
		agentops.BindingsCatalog(),
		broadcast.Catalog(),
		browser.Catalog(),
		canvas.Catalog(),
		canvas.ViewsCatalog(),
		commandcenter.Catalog(),
		child.Catalog(),
		delegation.Catalog(),
		desktop.Catalog(),
		devices.Catalog(),
		devices.WebCatalog(),
		devices.SetupCatalog(),
		effectops.Catalog(),
		capabilityeval.Catalog(),
		shellexec.Catalog(),
		federation.Catalog(),
		goals.Catalog(),
		principalops.GrantsCatalog(),
		handoff.Catalog(),
		imagegenmod.Catalog(),
		codeexec.Catalog(),
		schedule.Catalog(),
		schedule.ReminderCatalog(),
		schedule.AutomationCatalog(),
		knowledge.Catalog(),
		limitation.Catalog(),
		mcp.Catalog(),
		memory.Catalog(),
		model.Catalog(),
		principalops.OwnerCatalog(),
		principalops.PairingCatalog(),
		personaeval.Catalog(),
		plan.PlanCatalog(),
		plugin.Catalog(),
		principalops.PrincipalCatalog(),
		privacy.Catalog(),
		proactive.Catalog(),
		profile.Catalog(),
		halt.SafetyCatalog(),
		securityops.Catalog(),
		selfimprove.Catalog(),
		turnops.Catalog(),
		skills.Catalog(),
		staff.Catalog(),
		storageops.Catalog(),
		gitsync.Catalog(),
		avatar.Catalog(),
		talk.Catalog(),
		telephony.Catalog(),
		plan.TodoCatalog(),
		usage.Catalog(),
		voice.Catalog(),
		workflow.Catalog(),
		workspaceops.Catalog(),
		workspaceops.ProjectsCatalog(),
	}
	byID := make(map[string]operation.Descriptor, 128)
	for _, cat := range catalogs {
		for i := range cat.Descriptors {
			byID[cat.Descriptors[i].ID] = cat.Descriptors[i]
		}
	}
	return byID
}
