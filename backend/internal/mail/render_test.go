package mail

import (
	"strings"
	"testing"
)

// Every message the site sends is set in the same shell, so the brand and the
// surface are the same in all of them and a template only says its own part.
func TestEveryMessageIsSetInTheShell(t *testing.T) {
	cases := map[string]any{
		"verify":  map[string]string{"Name": "Ann", "URL": "https://downradar.info/verify?token=tok"},
		"reset":   map[string]string{"Name": "Ann", "URL": "https://downradar.info/reset?token=tok"},
		"deleted": map[string]string{"Name": "Ann", "URL": "https://downradar.info/contact"},
		"contact": map[string]string{"Name": "Ann", "Email": "ann@example.com", "Subject": "Hello", "Body": "line one\nline two"},
		"alert": map[string]any{
			"VendorName": "Example", "ComponentName": "Search",
			"What":        "Search on Example",
			"From":        map[string]string{"Key": "ok", "Label": "Operational", "Color": "#009252", "Tint": "#eaf4ed"},
			"To":          map[string]string{"Key": "warning", "Label": "Degraded", "Color": "#d6810c", "Tint": "#fcf3ea"},
			"ChangedAt":   "2026-10-17 08:15 UTC",
			"URL":         "https://downradar.info/example",
			"Unsubscribe": "https://downradar.info/alerts/unsubscribe?token=tok",
		},
	}

	for name, data := range cases {
		body, err := Render(name, data)
		if err != nil {
			t.Fatalf("Render(%s): %v", name, err)
		}

		for _, want := range []string{
			"<!doctype html>",
			"DownRadar",
			"Official status pages, aggregated",
			`<meta name="color-scheme" content="light dark" />`,
			"@media (prefers-color-scheme: dark)",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s does not contain %q:\n%s", name, want, body)
			}
		}

		// A colour written into a style attribute is a value a template can
		// refuse, and a refused one comes out as ZgotmplZ rather than as a
		// colour. It would be invisible in a test that only looked for words.
		if strings.Contains(body, "ZgotmplZ") {
			t.Errorf("%s has a value the template refused:\n%s", name, body)
		}
	}
}

// Both themes are in the shell, and every status badge has a dark counterpart of
// its own: a soft badge whose tint comes from the theme cannot inherit the light
// values in a dark inbox.
func TestTheShellCarriesADarkBadgeForEveryState(t *testing.T) {
	body, err := Render("alert", map[string]any{
		"VendorName": "Example", "What": "Example",
		"From":        map[string]string{"Key": "ok", "Label": "Operational", "Color": "#009252", "Tint": "#eaf4ed"},
		"To":          map[string]string{"Key": "error", "Label": "Major outage", "Color": "#e63238", "Tint": "#ffedeb"},
		"ChangedAt":   "2026-10-17 08:15 UTC",
		"URL":         "https://downradar.info/example",
		"Unsubscribe": "https://downradar.info/alerts/unsubscribe?token=tok",
	})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}

	for _, key := range []string{"ok", "info", "warning", "error", "unknown"} {
		if !strings.Contains(body, ".chip-"+key+" {") {
			t.Errorf("the shell has no dark rule for chip-%s", key)
		}
	}
}

// The incident email's title and status lines carry a light-mode inline colour.
// They need a class the dark block overrides, otherwise the inline value wins
// and leaves them dark on the dark panel.
func TestTheIncidentEmailHasADarkCounterpartForItsText(t *testing.T) {
	body, err := Render("incident", map[string]any{
		"VendorName":  "Example",
		"EventKind":   "incident_resolved",
		"Title":       "Elevated API errors",
		"Status":      "Resolved",
		"Impact":      "Major",
		"ChangedAt":   "2026-10-17 08:15 UTC",
		"URL":         "https://downradar.info/example",
		"IncidentURL": "https://status.example.com/incidents/1",
		"ActionLabel": "View the live status",
		"Unsubscribe": "https://downradar.info/alerts/unsubscribe?token=tok",
	})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !strings.Contains(body, ".ink {") || !strings.Contains(body, "color: #e3e8ef !important;") {
		t.Error("the shell has no dark rule for .ink text")
	}
	if count := strings.Count(body, `class="ink"`); count < 2 {
		t.Errorf("incident text has %d .ink classes, want title and status at least", count)
	}
	var panel string
	if i := strings.Index(body, `class="panel"`); i >= 0 {
		if j := strings.Index(body[i:], ">"); j >= 0 {
			panel = body[i : i+j]
		}
	}
	if !strings.Contains(panel, "border-radius:12px") {
		t.Fatalf("could not find the incident panel: %q", panel)
	}
	if !strings.Contains(body, ".panel {\n          background-color: #0b1017 !important;\n          border-color: #2c333f !important;\n          color: #e3e8ef !important;") {
		t.Error("the dark panel rule does not set a readable text colour")
	}
}

// What a visitor typed is text, not markup: a name from the form must not be
// able to put anything of its own into the email.
func TestRenderEscapesWhatCameFromAForm(t *testing.T) {
	body, err := Render("contact", map[string]string{
		"Name":    "<script>alert(1)</script>",
		"Email":   "ann@example.com",
		"Subject": "Hello",
		"Body":    "<b>bold</b>",
	})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}

	if strings.Contains(body, "<script>") || strings.Contains(body, "<b>bold</b>") {
		t.Errorf("markup from the form reached the email:\n%s", body)
	}
	if !strings.Contains(body, "&lt;script&gt;") {
		t.Errorf("the name is not in the email at all:\n%s", body)
	}
}

// A message that was typed over several lines keeps its line breaks, because
// they are part of what was written.
func TestNl2brKeepsTheLinesAndEscapesThem(t *testing.T) {
	got := string(nl2br("line one\nline two & <three>\r\nfour"))

	want := "line one<br />line two &amp; &lt;three&gt;<br />four"
	if got != want {
		t.Errorf("nl2br = %q, want %q", got, want)
	}
}

func TestRenderRefusesATemplateThatDoesNotExist(t *testing.T) {
	if _, err := Render("no-such-message", nil); err == nil {
		t.Error("a missing template was rendered rather than refused")
	}
}
