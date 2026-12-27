//go:build js

package app

import (
	"errors"
	"net/http"

	"connectrpc.com/connect"
	"github.com/mistgate/mistgate/internal/panel/auth"
)

const assistantUnavailableMessage = "assistant is available on the VPS edition"

type assistantUnavailableRPC struct{}

func (assistantUnavailableRPC) Handler(...connect.HandlerOption) (string, http.Handler) {
	return auth.AssistantServicePath, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case auth.AssistantGetAccessProcedure:
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Connect-Protocol-Version", "1")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"available":false,"reason":"edition"}`))
		case auth.AssistantGetSettingsProcedure,
			auth.AssistantUpdateSettingsProcedure,
			auth.AssistantSetNodeAddressesProcedure,
			auth.AssistantSetProviderKeyProcedure,
			auth.AssistantRemoveProviderKeyProcedure,
			auth.AssistantListProviderModelsProcedure,
			auth.AssistantListConversationsProcedure,
			auth.AssistantGetConversationProcedure,
			auth.AssistantDeleteConversationProcedure,
			auth.AssistantDeleteAllConversationsProcedure,
			auth.AssistantChatProcedure,
			auth.AssistantStopTurnProcedure,
			auth.AssistantApplyPlanProcedure,
			auth.AssistantDismissPlanProcedure,
			auth.AssistantCancelFollowUpProcedure,
			auth.AssistantListMemoryProcedure,
			auth.AssistantSaveMemoryProcedure,
			auth.AssistantDeleteMemoryProcedure,
			auth.AssistantForgetAllProcedure:
			writeAssistantUnavailable(w, r)
		default:
			http.NotFound(w, r)
		}
	})
}

func writeAssistantUnavailable(w http.ResponseWriter, r *http.Request) {
	err := connect.NewError(connect.CodeUnimplemented, errors.New(assistantUnavailableMessage))
	_ = connect.NewErrorWriter().Write(w, r, err)
}

func (k *core) newAssistantService() { k.asst = assistantUnavailableRPC{} }

func (k *core) assistantHandler() (string, http.Handler) {
	if k.asst == nil {
		return "", nil
	}
	return k.asst.Handler()
}

func (k *core) attachAssistantRuntime(http.Handler) {}
