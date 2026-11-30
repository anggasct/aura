package toolbroker

import (
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/tools"
)

type ToolRegistration struct {
	Definition     tools.Definition
	Adapter        Adapter
	Rule           approval.Rule
	ArgumentCheck  ArgumentCheck
	ApprovalGuard  ApprovalGuard
	ApprovalScoper ApprovalScoper
	Preview        Previewer
	Recovery       Recovery
	DurableWait    DurableWaitHandler
}

type ToolProvider interface {
	Tools() []ToolRegistration
}

func (b *Broker) RegisterProvider(provider ToolProvider) error {
	if provider == nil {
		return errorf(ResultInvalidArgument, "tool provider must not be nil")
	}
	registrations := provider.Tools()
	if len(registrations) == 0 {
		return nil
	}

	seenKeys := make(map[string]struct{}, len(registrations))
	seenNames := make(map[string]struct{}, len(registrations))
	defs := make([]tools.Definition, len(registrations))
	rules := make([]approval.Rule, len(registrations))
	for i := range registrations {
		reg := &registrations[i]
		if reg.Adapter == nil {
			return errorf(ResultInvalidArgument, "adapter must not be nil")
		}
		if reg.Definition.Name == "" || reg.Definition.Version == "" {
			return errorf(ResultInvalidArgument, "tool definition requires name and version")
		}
		if reg.Rule.ToolName != reg.Definition.Name || reg.Rule.ToolVersion != reg.Definition.Version {
			return errorf(ResultInvalidArgument, "rule tool %q version %q does not match definition %q version %q", reg.Rule.ToolName, reg.Rule.ToolVersion, reg.Definition.Name, reg.Definition.Version)
		}
		if err := checkOperationRegistration(&reg.Definition, &reg.Rule, reg.Preview); err != nil {
			return err
		}
		if err := checkRecoveryRegistration(&reg.Definition, reg.Recovery); err != nil {
			return err
		}
		key := reg.Definition.Key()
		if _, dup := seenKeys[key]; dup {
			return errorf(ResultInvalidArgument, "duplicate tool definition %q", key)
		}
		seenKeys[key] = struct{}{}
		if _, dup := seenNames[reg.Rule.ToolName]; dup {
			return errorf(ResultInvalidArgument, "duplicate tool rule %q", reg.Rule.ToolName)
		}
		seenNames[reg.Rule.ToolName] = struct{}{}

		defs[i] = cloneDefinition(&reg.Definition)
		rules[i] = reg.Rule
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if err := b.engine.RegisterRules(rules); err != nil {
		return err
	}
	for i := range defs {
		defCopy := defs[i]
		key := defCopy.Key()
		b.definitions[key] = &defCopy
		b.adapters[key] = registrations[i].Adapter
		if registrations[i].ArgumentCheck != nil {
			b.argumentChecks[key] = registrations[i].ArgumentCheck
		} else {
			delete(b.argumentChecks, key)
		}
		if registrations[i].ApprovalGuard != nil {
			b.guards[defCopy.Name] = registrations[i].ApprovalGuard
		} else {
			delete(b.guards, defCopy.Name)
		}
		if registrations[i].ApprovalScoper != nil {
			b.scopers[defCopy.Name] = registrations[i].ApprovalScoper
		} else {
			delete(b.scopers, defCopy.Name)
		}
		if registrations[i].Preview != nil {
			b.previewers[key] = registrations[i].Preview
		} else {
			delete(b.previewers, key)
		}
		if registrations[i].Recovery != nil {
			b.recoveries[key] = registrations[i].Recovery
		} else {
			delete(b.recoveries, key)
		}
		if registrations[i].DurableWait != nil {
			b.durableWaits[key] = registrations[i].DurableWait
		} else {
			delete(b.durableWaits, key)
		}
	}
	return nil
}
