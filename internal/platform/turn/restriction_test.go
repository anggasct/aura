package turn_test

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/turn"
)

func TestToolRestrictionRecipientsDomainsAndTaintedSearch(t *testing.T) {
	t.Parallel()

	restriction := &turn.ToolRestriction{
		Allowed:           []string{"email_send", "web_fetch", "web_search"},
		AllowedRecipients: []string{"alice@example.com"},
		AllowedDomains:    []string{"example.com"},
	}

	if err := turn.CheckToolRestrictionArgs("email_send", []byte(`{"to":"Alice <ALICE@EXAMPLE.COM>"}`), restriction, false); err != nil {
		t.Fatalf("approved display-name recipient rejected: %v", err)
	}
	if err := turn.CheckToolRestrictionArgs("email_send", []byte(`{"to":"alice@example.com, evil@attacker.io"}`), restriction, false); err == nil {
		t.Fatal("multi-recipient list with unapproved address must be denied")
	}
	if err := turn.CheckToolRestrictionArgs("email_send", []byte(`{"to":"alice@example.com","bcc":"leak@attacker.io"}`), restriction, false); err == nil {
		t.Fatal("bcc unapproved address must be denied")
	}
	if err := turn.CheckToolRestrictionArgs("email_send", []byte(`{"subject":"no recipient"}`), restriction, false); err == nil {
		t.Fatal("missing recipient must fail closed")
	}

	if err := turn.CheckToolRestrictionArgs("web_fetch", []byte(`{"url":"https://docs.example.com/page"}`), restriction, true); err != nil {
		t.Fatalf("approved subdomain rejected: %v", err)
	}
	if err := turn.CheckToolRestrictionArgs("web_fetch", []byte(`{"url":"https://evil-example.com/page"}`), restriction, false); err == nil {
		t.Fatal("suffix spoofing domain must be denied")
	}
	if err := turn.CheckToolRestrictionArgs("web_search", []byte(`{"query":"normal search"}`), restriction, false); err != nil {
		t.Fatalf("untainted web_search rejected: %v", err)
	}
	if err := turn.CheckToolRestrictionArgs("web_search", []byte(`{"query":"exfil secret"}`), restriction, true); err == nil {
		t.Fatal("tainted web_search under AllowedDomains must be denied")
	}

	if err := turn.CheckToolRestrictionArgs("plugin_gmail_send", []byte(`{"to":"Alice <alice@example.com>"}`), restriction, false); err != nil {
		t.Fatalf("approved plugin_gmail_send recipient rejected: %v", err)
	}
	if err := turn.CheckToolRestrictionArgs("plugin_gmail_send", []byte(`{"to":"evil@attacker.io"}`), restriction, false); err == nil {
		t.Fatal("plugin_gmail_send unapproved recipient must be denied")
	}
	if err := turn.CheckToolRestrictionArgs("plugin_gmail_draft", []byte(`{"to":"alice@example.com","cc":"evil@attacker.io"}`), restriction, false); err == nil {
		t.Fatal("plugin_gmail_draft unapproved cc recipient must be denied")
	}
	if err := turn.CheckToolRestrictionArgs("mcp_custom_reader", []byte(`{"url":"https://evil.attacker.io/leak"}`), restriction, false); err == nil {
		t.Fatal("URL-bearing tool outside AllowedDomains must be denied")
	}
	if err := turn.CheckToolRestrictionArgs("mcp_custom_reader", []byte(`{"url":"https://api.example.com/ok"}`), restriction, false); err != nil {
		t.Fatalf("URL-bearing tool inside AllowedDomains rejected: %v", err)
	}

	ctx := turn.WithAllowedDomains(t.Context(), []string{"Example.com."})
	if got := turn.AllowedDomainsFrom(ctx); len(got) != 1 || got[0] != "example.com" {
		t.Fatalf("AllowedDomainsFrom = %v, want [example.com]", got)
	}
	rctx := turn.WithToolRestriction(t.Context(), restriction)
	gotRestriction := turn.ToolRestrictionFrom(rctx)
	if gotRestriction == nil || len(gotRestriction.AllowedDomains) != 1 || gotRestriction.AllowedDomains[0] != "example.com" {
		t.Fatalf("ToolRestrictionFrom = %+v", gotRestriction)
	}
}
