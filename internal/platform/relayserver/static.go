package relayserver

import (
	"bytes"
	"encoding/json"
	"html/template"
	"net/http"
)

const pairPageCSP = "default-src 'none'; style-src 'unsafe-inline'; img-src 'none'; script-src 'none'; connect-src 'none'; font-src 'none'; frame-ancestors 'none'; form-action 'none'; base-uri 'none'"

const pairPageTemplateSource = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Install Aura for Android</title>
<style>
:root{color-scheme:light dark;--bg:#f8f9fb;--card:#ffffff;--ink:#111827;--muted:#4b5563;--line:#e5e7eb;--btn:#111827;--btn-ink:#ffffff}
@media (prefers-color-scheme:dark){:root{--bg:#0b0f17;--card:#131a26;--ink:#f3f4f6;--muted:#9ca3af;--line:#263042;--btn:#f3f4f6;--btn-ink:#0b0f17}}
*{box-sizing:border-box}
body{margin:0;padding:24px 16px;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;background:var(--bg);color:var(--ink);line-height:1.5}
main{max-width:520px;margin:0 auto;background:var(--card);border:1px solid var(--line);border-radius:16px;padding:28px 24px}
h1{margin:0 0 10px;font-size:24px;line-height:1.25}
p{margin:0 0 14px;color:var(--muted)}
.cta{display:block;width:100%;text-align:center;text-decoration:none;background:var(--btn);color:var(--btn-ink);font-weight:600;padding:14px 18px;border-radius:10px;margin:20px 0}
ol{margin:0 0 18px;padding-left:20px;color:var(--ink)}
li{margin-bottom:8px}
.note{padding:12px 14px;border:1px solid var(--line);border-radius:10px;margin-top:16px;font-size:14px;color:var(--ink)}
.privacy{margin-top:20px;padding-top:16px;border-top:1px solid var(--line);font-size:13px;color:var(--muted)}
</style>
</head>
<body>
<main>
<h1>Connect your phone to Aura</h1>
<p>Aura is your personal AI assistant running on your own computer. Install the Android app to connect your phone.</p>
{{if .AppURL}}<a class="cta" href="{{.AppURL}}">Download Aura for Android</a>{{else}}<p class="note">Download link is not configured on this relay yet. Download Aura for Android from your server operator or GitHub releases.</p>{{end}}
<ol>
<li>Download the Aura Android installer above.</li>
<li>Open the downloaded file and allow installing apps from your browser when Android asks.</li>
<li>Finish the installation, then scan the code again.</li>
</ol>
<p class="note"><strong>Already installed?</strong> Open Aura and scan from there.</p>
<div class="privacy">
<p>Chats, files, and device credentials stay end-to-end encrypted between your phone and your computer. This connection service can see which server key and network address are connected, when connections happen, how much encrypted data flows, and that this page was opened.</p>
</div>
</main>
</body>
</html>
`

var pairPageTemplate = template.Must(template.New("pair-page").Parse(pairPageTemplateSource))

type pairPageData struct {
	AppURL string
}

type assetLinkStatement struct {
	Relation []string        `json:"relation"`
	Target   assetLinkTarget `json:"target"`
}

type assetLinkTarget struct {
	Namespace              string   `json:"namespace"`
	PackageName            string   `json:"package_name"`
	SHA256CertFingerprints []string `json:"sha256_cert_fingerprints"`
}

func renderPairPageHTML(appURL string) ([]byte, error) {
	var buf bytes.Buffer
	if err := pairPageTemplate.Execute(&buf, pairPageData{AppURL: appURL}); err != nil {
		return nil, errWrap(ErrorCodeInvalidArgument, "render static pair page", err)
	}
	return buf.Bytes(), nil
}

func renderAssetLinksJSON(packageName string, fingerprints []string) ([]byte, error) {
	if len(fingerprints) == 0 {
		return []byte("[]\n"), nil
	}
	statements := []assetLinkStatement{
		{
			Relation: []string{"delegate_permission/common.handle_all_urls"},
			Target: assetLinkTarget{
				Namespace:              "android_app",
				PackageName:            packageName,
				SHA256CertFingerprints: fingerprints,
			},
		},
	}
	raw, err := json.MarshalIndent(statements, "", "  ")
	if err != nil {
		return nil, errWrap(ErrorCodeInvalidArgument, "marshal assetlinks", err)
	}
	return append(raw, '\n'), nil
}

func (s *Server) handleStaticPairPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", pairPageCSP)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(s.pairPageHTML)
	}
}

func (s *Server) handleAssetLinks(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(s.assetLinksJSON)
	}
}
