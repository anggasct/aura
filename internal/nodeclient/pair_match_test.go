package nodeclient

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/relayproto"
)

func TestNodeClientPairMatchAndAPILevelGating(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		apiLevel  int
		wantMatch bool
	}{
		{name: "lower_api_level_omits_match", apiLevel: 1, wantMatch: false},
		{name: "current_api_level_sends_match_1", apiLevel: 2, wantMatch: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			id, err := appdevice.LoadOrCreateIdentity(t.TempDir())
			if err != nil {
				t.Fatalf("LoadOrCreateIdentity: %v", err)
			}
			var gotRedeem map[string]any
			var gotPubB64 string
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/app/identity":
					proof, pErr := id.SignIdentityChallenge(r.URL.Query().Get("nonce"), srv.URL)
					if pErr != nil {
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					proof.APILevel = tc.apiLevel
					_ = json.NewEncoder(w).Encode(proof)
				case "/v1/app/pair/redeem":
					dec := json.NewDecoder(r.Body)
					if !tc.wantMatch {
						dec.DisallowUnknownFields()
					}
					if tc.wantMatch {
						if dErr := dec.Decode(&gotRedeem); dErr != nil {
							w.WriteHeader(http.StatusBadRequest)
							return
						}
						gotPubB64, _ = gotRedeem["public_key_b64"].(string)
					} else {
						var legacy struct {
							SetupCode             string   `json:"setup_code"`
							DeviceName            string   `json:"device_name"`
							Platform              string   `json:"platform"`
							PublicKeyAlg          string   `json:"public_key_alg"`
							PublicKeyB64          string   `json:"public_key_b64"`
							RequestedCapabilities []string `json:"requested_capabilities"`
							RequestedRole         string   `json:"requested_role"`
						}
						if dErr := dec.Decode(&legacy); dErr != nil {
							w.WriteHeader(http.StatusBadRequest)
							return
						}
						gotPubB64 = legacy.PublicKeyB64
					}
					w.WriteHeader(http.StatusAccepted)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"request_id": "pair_node_test_1",
						"poll_token": "poll_node_tok_1",
						"expires_at": time.Now().Add(5 * time.Minute).UTC().Format(time.RFC3339),
					})
				case "/v1/app/pair/status/pair_node_test_1":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"request_id": "pair_node_test_1",
						"state":      "approved",
						"device_id":  "dev_node_1",
						"credential": "aura_dev_node_secret",
					})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()

			parsed, err := ParsePairURI("aura://pair?url=" + srv.URL + "&code=abcd1234-efgh5678ijkl9012&fp=" + id.Fingerprint())
			if err != nil {
				t.Fatalf("ParsePairURI: %v", err)
			}
			verified, err := VerifyServerIdentityDetailed(t.Context(), srv.Client(), parsed.BaseURL, parsed.Fingerprint)
			if err != nil {
				t.Fatalf("VerifyServerIdentityDetailed: %v", err)
			}
			if verified.APILevel != tc.apiLevel {
				t.Fatalf("verified.APILevel = %d, want %d", verified.APILevel, tc.apiLevel)
			}

			var observedMatch, observedReqID string
			creds, err := CompletePairingWithOptions(t.Context(), srv.Client(), parsed, verified.PublicKeyEd25519, &PairOptions{
				DeviceName:     "Lab Server",
				PollInterval:   10 * time.Millisecond,
				ServerAPILevel: verified.APILevel,
				OnMatchNumber: func(matchNumber, requestID string) {
					observedMatch = matchNumber
					observedReqID = requestID
				},
			})
			if err != nil {
				t.Fatalf("CompletePairingWithOptions: %v", err)
			}
			if creds.DeviceID != "dev_node_1" {
				t.Fatalf("DeviceID = %q", creds.DeviceID)
			}
			if observedReqID != "pair_node_test_1" {
				t.Fatalf("observedReqID = %q", observedReqID)
			}
			wantNum, err := relayproto.PairMatchNumberFromBase64("pair_node_test_1", appdevice.KeyAlgEd25519, gotPubB64, id.Fingerprint())
			if err != nil {
				t.Fatalf("PairMatchNumberFromBase64: %v", err)
			}
			if observedMatch != wantNum {
				t.Fatalf("observed match number = %q, want %q", observedMatch, wantNum)
			}
			if tc.wantMatch {
				if v, ok := gotRedeem["match"].(float64); !ok || int(v) != 1 {
					t.Fatalf("expected match=1 in redeem body, got %+v", gotRedeem["match"])
				}
			}
		})
	}
}
