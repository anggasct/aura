package app

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strings"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/sqlite"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type retiredRef struct{ place, id, effect string }

// retiredConfigRefs lists the places in the config file that still name a persona
// that no longer ships. It reads the config only, so it also works offline.
func retiredConfigRefs(cfg *appconfig.Config, registry *auraagent.Registry) []retiredRef {
	var refs []retiredRef
	add := func(place, id, effect string) {
		if _, kept := registry.Lookup(id); !kept && auraagent.IsRetiredBuiltinID(id) {
			refs = append(refs, retiredRef{place: place, id: id, effect: effect})
		}
	}
	if cfg.Agents != nil {
		for i := range cfg.Agents.Definitions {
			for _, target := range cfg.Agents.Definitions[i].DelegatesTo {
				add(fmt.Sprintf("agents.definitions[%d].delegates_to", i), target, "General is used instead")
			}
		}
	}
	for _, account := range channelAccounts(&cfg.Channels) {
		add(account.Field+".persona", account.Persona, "the account is switched off")
	}
	for i := range cfg.Bindings {
		add(fmt.Sprintf("bindings[%d].persona", i), cfg.Bindings[i].Persona, "the binding is switched off")
	}
	return refs
}

func logRetiredConfigRefs(ctx context.Context, cfg *appconfig.Config, registry *auraagent.Registry, logger *slog.Logger) {
	for _, ref := range retiredConfigRefs(cfg, registry) {
		logger.WarnContext(ctx, "the config names a persona that no longer exists", "component", "persona", "agent_id", ref.id, "place", ref.place, "effect", ref.effect)
	}
}

// reconcileRetiredPersonas looks at stored references to personas that no longer
// ship, says where each one is, and moves what has a safe default. Everything else
// is refused when it next runs, because the persona is not registered. It never
// stops the start and never gives a reference more rights.
func reconcileRetiredPersonas(ctx context.Context, db *sql.DB, registry *auraagent.Registry, logger *slog.Logger) {
	if db == nil || registry == nil {
		return
	}
	for _, id := range auraagent.RetiredIDs() {
		if _, kept := registry.Lookup(id); kept {
			continue
		}
		warn := func(place, effect string, count int64) {
			logger.WarnContext(ctx, "a stored reference names a persona that no longer exists", "component", "persona", "agent_id", id, "place", place, "count", count, "effect", effect)
		}
		for _, place := range []struct{ name, effect, query string }{
			{"api_key", "the key is refused; create a new one", `SELECT COUNT(*) FROM api_key WHERE persona_id = ? AND revoked_at IS NULL`},
			{"goal", "its runs are refused; move it to another persona", `SELECT COUNT(*) FROM goal WHERE agent_id = ? AND status IN ('draft','pending_approval','active','watching','waiting_answer','paused','paused_budget','paused_dependency')`},
			{"workflow_definition", "the workflow needs a new approval", `SELECT COUNT(*) FROM workflow_definition WHERE instr(spec_json, '"' || ? || '"') > 0`},
		} {
			var count int64
			if err := db.QueryRowContext(ctx, place.query, id).Scan(&count); err != nil {
				logger.WarnContext(ctx, "retired persona check failed", "component", "persona", "place", place.name, "error", err)
				continue
			}
			if count > 0 {
				warn(place.name, place.effect, count)
			}
		}
		cleared, err := db.ExecContext(ctx, `UPDATE project SET default_persona_id = '' WHERE default_persona_id = ?`, id)
		if err != nil {
			logger.WarnContext(ctx, "retired persona check failed", "component", "persona", "place", "project", "error", err)
		} else if count, _ := cleared.RowsAffected(); count > 0 {
			warn("project", "new chats of the project start with Aura", count)
		}
		moved, err := moveRetiredChats(ctx, db, registry, id)
		if err != nil {
			logger.WarnContext(ctx, "retired persona check failed", "component", "persona", "place", "chat", "error", err)
		}
		if moved > 0 {
			warn("chat", "Aura answers these chats from now on", moved)
		}
	}
}

// moveRetiredChats hands the owner's app and terminal chats of a retired persona
// to Aura and says so once in each. History keeps its author. Channel sessions
// stay: a binding that is switched off must not reach Aura.
func moveRetiredChats(ctx context.Context, db *sql.DB, registry *auraagent.Registry, id string) (int64, error) {
	rows, err := db.QueryContext(ctx, `SELECT id FROM session WHERE agent_id = ? AND origin IN ('app','terminal')`, id)
	if err != nil {
		return 0, err
	}
	var sessions []string
	for rows.Next() {
		var sessionID string
		if err := rows.Scan(&sessionID); err != nil {
			_ = rows.Close()
			return 0, err
		}
		sessions = append(sessions, sessionID)
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	main, _ := registry.Lookup(auraagent.DefaultID)
	text := strings.ReplaceAll(main.Message(auraagent.MessagePersonaRetired), "{persona}", auraagent.RetiredName(id))
	turns := turnstore.NewTurnStore(db)
	var moved int64
	for _, sessionID := range sessions {
		err := sqlite.RunInImmediateTx(ctx, db, func(ctx context.Context) error {
			sequence, err := turns.AllocateSequence(ctx, sessionID)
			if err != nil {
				return err
			}
			event, err := turnstore.RuntimeEventFromLLM(sessionID, "", &llm.Event{
				ID:          fmt.Sprintf("persona-retired:%s", sessionID),
				Timestamp:   time.Now().UTC(),
				Author:      auraagent.DefaultID,
				LLMResponse: llm.LLMResponse{Content: llm.NewContentFromText(text, llm.RoleModel)},
			})
			if err != nil {
				return err
			}
			event.Sequence = sequence
			if err := turns.AppendEvent(ctx, &event); err != nil {
				return err
			}
			_, err = sqlite.Conn(ctx, db).ExecContext(ctx, `UPDATE session SET agent_id = ? WHERE id = ?`, auraagent.DefaultID, sessionID)
			return err
		})
		if err != nil {
			return moved, fmt.Errorf("move chat %s: %w", sessionID, err)
		}
		moved++
	}
	return moved, nil
}
