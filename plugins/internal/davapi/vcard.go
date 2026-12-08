package davapi

import (
	"strings"
	"time"

	"github.com/anggasct/aura/plugins/internal/googleapi"
)

type Contact struct {
	UID          string
	DisplayName  string
	GivenName    string
	FamilyName   string
	Emails       []string
	Phones       []string
	Organization string
	Title        string
	Notes        string
}

type ContactWrite struct {
	UID          string
	DisplayName  string
	GivenName    string
	FamilyName   string
	Emails       []string
	Phones       []string
	Organization string
	Title        string
	Notes        string
	Now          time.Time
}

type ContactPatch struct {
	DisplayName  *string
	GivenName    *string
	FamilyName   *string
	Emails       *[]string
	Phones       *[]string
	Organization *string
	Title        *string
	Notes        *string
	Now          time.Time
}

func splitEscapedSemi(raw string) []string {
	var parts []string
	var cur strings.Builder
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\\' && i+1 < len(raw) {
			cur.WriteByte(raw[i])
			i++
			cur.WriteByte(raw[i])
			continue
		}
		if raw[i] == ';' {
			parts = append(parts, UnescapeICalText(cur.String()))
			cur.Reset()
			continue
		}
		cur.WriteByte(raw[i])
	}
	parts = append(parts, UnescapeICalText(cur.String()))
	return parts
}

func ParseContact(raw string) (Contact, error) {
	lines := UnfoldLines(raw)
	var (
		c      Contact
		found  bool
		inCard bool
	)
	for _, line := range lines {
		name, _, val, ok := splitContentLine(line)
		if !ok {
			continue
		}
		if dot := strings.LastIndexByte(name, '.'); dot >= 0 {
			name = name[dot+1:]
		}
		if name == "BEGIN" && strings.EqualFold(strings.TrimSpace(val), "VCARD") {
			inCard = true
			found = true
			continue
		}
		if name == "END" && strings.EqualFold(strings.TrimSpace(val), "VCARD") {
			break
		}
		if !inCard {
			continue
		}
		switch name {
		case "UID":
			c.UID = strings.TrimSpace(val)
		case "FN":
			c.DisplayName = UnescapeICalText(val)
		case "N":
			parts := splitEscapedSemi(val)
			if len(parts) > 0 {
				c.FamilyName = parts[0]
			}
			if len(parts) > 1 {
				c.GivenName = parts[1]
			}
		case "EMAIL":
			if v := strings.TrimSpace(UnescapeICalText(val)); v != "" {
				c.Emails = append(c.Emails, v)
			}
		case "TEL":
			if v := strings.TrimSpace(UnescapeICalText(val)); v != "" {
				c.Phones = append(c.Phones, v)
			}
		case "ORG":
			parts := splitEscapedSemi(val)
			if len(parts) > 0 {
				c.Organization = parts[0]
			}
		case "TITLE":
			c.Title = UnescapeICalText(val)
		case "NOTE":
			c.Notes = UnescapeICalText(val)
		}
	}
	if !found {
		return Contact{}, googleapi.Fail(googleapi.CodeInvalidUpstreamResponse)
	}
	return c, nil
}

func BuildContact(w *ContactWrite) (string, error) {
	if w == nil || ValidateUID(w.UID) != nil {
		return "", googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	fn := strings.TrimSpace(w.DisplayName)
	if fn == "" {
		fn = strings.TrimSpace(w.GivenName + " " + w.FamilyName)
	}
	if fn == "" && len(w.Emails) > 0 {
		fn = w.Emails[0]
	}
	now := w.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	lines := []string{
		"BEGIN:VCARD",
		"VERSION:3.0",
		"UID:" + w.UID,
		"FN:" + EscapeICalText(fn),
		"N:" + EscapeICalText(w.FamilyName) + ";" + EscapeICalText(w.GivenName) + ";;;",
	}
	for _, email := range w.Emails {
		lines = append(lines, "EMAIL:"+EscapeICalText(email))
	}
	for _, phone := range w.Phones {
		lines = append(lines, "TEL:"+EscapeICalText(phone))
	}
	if w.Organization != "" {
		lines = append(lines, "ORG:"+EscapeICalText(w.Organization))
	}
	if w.Title != "" {
		lines = append(lines, "TITLE:"+EscapeICalText(w.Title))
	}
	if w.Notes != "" {
		lines = append(lines, "NOTE:"+EscapeICalText(w.Notes))
	}
	lines = append(lines, "REV:"+now.UTC().Format("20060102T150405Z"), "END:VCARD")
	return renderICalLines(lines), nil
}

func PatchContact(raw string, p *ContactPatch) (string, error) {
	if p == nil {
		return "", googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	existing, err := ParseContact(raw)
	if err != nil {
		return "", err
	}
	lines := UnfoldLines(raw)
	now := p.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	revLine := "REV:" + now.UTC().Format("20060102T150405Z")

	updates := map[string][]string{}
	removals := map[string]bool{}
	if p.DisplayName != nil {
		updates["FN"] = []string{"FN:" + EscapeICalText(*p.DisplayName)}
	}
	if p.GivenName != nil || p.FamilyName != nil {
		given := existing.GivenName
		family := existing.FamilyName
		if p.GivenName != nil {
			given = *p.GivenName
		}
		if p.FamilyName != nil {
			family = *p.FamilyName
		}
		rest := extractNRest(lines)
		updates["N"] = []string{"N:" + EscapeICalText(family) + ";" + EscapeICalText(given) + ";" + EscapeICalText(rest[0]) + ";" + EscapeICalText(rest[1]) + ";" + EscapeICalText(rest[2])}
	}
	if p.Emails != nil {
		if len(*p.Emails) == 0 {
			removals["EMAIL"] = true
		} else {
			items := make([]string, 0, len(*p.Emails))
			for _, e := range *p.Emails {
				items = append(items, "EMAIL:"+EscapeICalText(e))
			}
			updates["EMAIL"] = items
		}
	}
	if p.Phones != nil {
		if len(*p.Phones) == 0 {
			removals["TEL"] = true
		} else {
			items := make([]string, 0, len(*p.Phones))
			for _, ph := range *p.Phones {
				items = append(items, "TEL:"+EscapeICalText(ph))
			}
			updates["TEL"] = items
		}
	}
	if p.Organization != nil {
		if *p.Organization == "" {
			removals["ORG"] = true
		} else {
			updates["ORG"] = []string{"ORG:" + EscapeICalText(*p.Organization)}
		}
	}
	if p.Title != nil {
		if *p.Title == "" {
			removals["TITLE"] = true
		} else {
			updates["TITLE"] = []string{"TITLE:" + EscapeICalText(*p.Title)}
		}
	}
	if p.Notes != nil {
		if *p.Notes == "" {
			removals["NOTE"] = true
		} else {
			updates["NOTE"] = []string{"NOTE:" + EscapeICalText(*p.Notes)}
		}
	}

	out := make([]string, 0, len(lines)+8)
	inCard := false
	patched := false
	applied := map[string]bool{}
	revSeen := false

	for _, line := range lines {
		name, _, val, ok := splitContentLine(line)
		if !ok {
			out = append(out, line)
			continue
		}
		baseName := name
		if dot := strings.LastIndexByte(baseName, '.'); dot >= 0 {
			baseName = baseName[dot+1:]
		}
		if baseName == "BEGIN" && strings.EqualFold(strings.TrimSpace(val), "VCARD") && !patched {
			inCard = true
			out = append(out, line)
			continue
		}
		if baseName == "END" && strings.EqualFold(strings.TrimSpace(val), "VCARD") && inCard {
			for _, k := range []string{"FN", "N", "EMAIL", "TEL", "ORG", "TITLE", "NOTE"} {
				if repl, has := updates[k]; has && !applied[k] {
					out = append(out, repl...)
					applied[k] = true
				}
			}
			if !revSeen {
				out = append(out, revLine)
			}
			inCard = false
			patched = true
			out = append(out, line)
			continue
		}
		if !inCard {
			out = append(out, line)
			continue
		}
		if baseName == "REV" {
			out = append(out, revLine)
			revSeen = true
			continue
		}
		if removals[baseName] {
			continue
		}
		if repl, has := updates[baseName]; has {
			if !applied[baseName] {
				out = append(out, repl...)
				applied[baseName] = true
			}
			continue
		}
		out = append(out, line)
	}
	if !patched {
		return "", googleapi.Fail(googleapi.CodeInvalidUpstreamResponse)
	}
	return renderICalLines(out), nil
}

func extractNRest(lines []string) [3]string {
	var rest [3]string
	inCard := false
	for _, line := range lines {
		name, _, val, ok := splitContentLine(line)
		if !ok {
			continue
		}
		if dot := strings.LastIndexByte(name, '.'); dot >= 0 {
			name = name[dot+1:]
		}
		if name == "BEGIN" && strings.EqualFold(strings.TrimSpace(val), "VCARD") {
			inCard = true
			continue
		}
		if name == "END" && strings.EqualFold(strings.TrimSpace(val), "VCARD") {
			break
		}
		if !inCard || name != "N" {
			continue
		}
		parts := splitEscapedSemi(val)
		for i := range 3 {
			if i+2 < len(parts) {
				rest[i] = parts[i+2]
			}
		}
		break
	}
	return rest
}
