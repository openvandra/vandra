//go:build pireal

package pi

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bowl42/modelwire/dialect/openai/responses"
	"github.com/Bowl42/modelwire/neutral"
	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/bridgewire"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestRealResponsesRetainsTheLendersStreamError(t *testing.T) {
	a := realAgent(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writer, err := bridgewire.NewWriter(responses.Responses, w, &neutral.Request{Model: "synthetic-model", Stream: true})
		if err != nil {
			t.Error(err)
			return
		}
		if err := writer.Send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Thinking{Thinking: &apppb.BridgeThinking{Text: "synthetic thought"}}}); err != nil {
			t.Error(err)
			return
		}
		if err := writer.Send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: &apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED, Message: "synthetic lender rejection"}}}); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	secret := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(secret, []byte("synthetic-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	session := realSession(t, levelAsk)
	session.Model = "synthetic-model"
	session.Provider = &app.Provider{ID: "synthetic", Name: "Lender", Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, Dialect: "openai.responses", BaseURL: server.URL + "/v1", SecretFile: secret, Models: []string{"synthetic-model"}}
	err := a.Turn(ctxFor(t), session, app.Prompt{Text: "fail after thinking"}, &recorder{})
	if err == nil || !strings.Contains(err.Error(), "synthetic lender rejection") {
		t.Fatalf("lender error was hidden: %v", err)
	}
}
