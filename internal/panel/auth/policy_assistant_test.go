package auth

import (
	"strings"
	"testing"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
)

// The strings of policy.go are the generated names, and none is missing: the Cloudflare edition has only the strings.
func TestAssistantProcedureNames(t *testing.T) {
	names := map[string]string{
		AssistantGetAccessProcedure:              adminv1connect.AssistantServiceGetAssistantAccessProcedure,
		AssistantGetSettingsProcedure:            adminv1connect.AssistantServiceGetAssistantSettingsProcedure,
		AssistantUpdateSettingsProcedure:         adminv1connect.AssistantServiceUpdateAssistantSettingsProcedure,
		AssistantSetNodeAddressesProcedure:       adminv1connect.AssistantServiceSetAssistantNodeAddressesProcedure,
		AssistantSetProviderKeyProcedure:         adminv1connect.AssistantServiceSetProviderKeyProcedure,
		AssistantRemoveProviderKeyProcedure:      adminv1connect.AssistantServiceRemoveProviderKeyProcedure,
		AssistantListProviderModelsProcedure:     adminv1connect.AssistantServiceListProviderModelsProcedure,
		AssistantListConversationsProcedure:      adminv1connect.AssistantServiceListConversationsProcedure,
		AssistantRecentQuestionsProcedure:        adminv1connect.AssistantServiceRecentQuestionsProcedure,
		AssistantGetConversationProcedure:        adminv1connect.AssistantServiceGetConversationProcedure,
		AssistantDeleteConversationProcedure:     adminv1connect.AssistantServiceDeleteConversationProcedure,
		AssistantDeleteAllConversationsProcedure: adminv1connect.AssistantServiceDeleteAllConversationsProcedure,
		AssistantChatProcedure:                   adminv1connect.AssistantServiceChatProcedure,
		AssistantStopTurnProcedure:               adminv1connect.AssistantServiceStopTurnProcedure,
		AssistantApplyPlanProcedure:              adminv1connect.AssistantServiceApplyPlanProcedure,
		AssistantDismissPlanProcedure:            adminv1connect.AssistantServiceDismissPlanProcedure,
		AssistantCancelFollowUpProcedure:         adminv1connect.AssistantServiceCancelFollowUpProcedure,
		AssistantListMemoryProcedure:             adminv1connect.AssistantServiceListMemoryProcedure,
		AssistantSaveMemoryProcedure:             adminv1connect.AssistantServiceSaveMemoryProcedure,
		AssistantDeleteMemoryProcedure:           adminv1connect.AssistantServiceDeleteMemoryProcedure,
		AssistantUndoMemoryProcedure:             adminv1connect.AssistantServiceUndoMemoryProcedure,
		AssistantForgetAllProcedure:              adminv1connect.AssistantServiceForgetAllProcedure,
	}
	for got, want := range names {
		if got != want {
			t.Errorf("policy constant %q differs from the generated procedure %q", got, want)
		}
	}
	service := adminv1.File_mistgate_admin_v1_assistant_proto.Services().ByName("AssistantService")
	for i := range service.Methods().Len() {
		path := "/" + string(service.FullName()) + "/" + string(service.Methods().Get(i).Name())
		if _, ok := names[path]; !ok {
			t.Errorf("%s has no string in policy.go", path)
		}
	}
	if want := "/" + adminv1connect.AssistantServiceName + "/"; AssistantServicePath != want || !strings.HasPrefix(AssistantChatProcedure, want) {
		t.Errorf("the path of the service = %q, want %q", AssistantServicePath, want)
	}
}
