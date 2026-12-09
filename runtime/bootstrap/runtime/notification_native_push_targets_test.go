package runtime

import (
	"context"
	"reflect"
	"strings"
	"testing"

	integrationsdk "github.com/domainry/domainry-integration-sdk"
	"github.com/domainry/domainry-notification-sdk/contract"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

type notificationWebPushProbe struct {
	tenantID string
	userID   string
	values   []integrationsdk.WebPushSubscription
}

func (*notificationWebPushProbe) Readiness(context.Context, string) (integrationsdk.WebPushReadiness, error) {
	return integrationsdk.WebPushReadiness{}, nil
}
func (p *notificationWebPushProbe) List(_ context.Context, tenantID, userID string) ([]integrationsdk.WebPushSubscription, error) {
	p.tenantID, p.userID = tenantID, userID
	return p.values, nil
}
func (*notificationWebPushProbe) Upsert(context.Context, string, string, string, integrationsdk.WebPushSubscriptionInput) (integrationsdk.WebPushSubscription, error) {
	return integrationsdk.WebPushSubscription{}, nil
}
func (*notificationWebPushProbe) Revoke(context.Context, string, string, string) (integrationsdk.WebPushSubscription, error) {
	return integrationsdk.WebPushSubscription{}, nil
}
func (*notificationWebPushProbe) CleanupExpired(context.Context, string) (int, error) { return 0, nil }

type notificationNativePushRecordReaderProbe struct {
	tenantID string
	object   definitionmodel.ObjectSchema
	query    recordmodel.RecordListQuery
	result   recordmodel.RecordPageResult
	err      error
}

func (p *notificationNativePushRecordReaderProbe) ListRecords(_ context.Context, tenantID string, object definitionmodel.ObjectSchema, query recordmodel.RecordListQuery) (recordmodel.RecordPageResult, error) {
	p.tenantID, p.object, p.query = tenantID, object, query
	return p.result, p.err
}

func TestNotificationNativePushTargetResolverReadsLatestActiveProviderToken(t *testing.T) {
	probe := &notificationNativePushRecordReaderProbe{result: recordmodel.RecordPageResult{Items: []recordmodel.Record{{Data: map[string]any{"push_token": " fcm-token "}}}}}
	resolver, err := newNotificationNativePushTargetResolver(probe, []definitionmodel.ObjectSchema{notificationNativePushObject(true)}, []runtimeext.NotificationNativePushTargetDefinition{notificationNativePushDefinition()})
	if err != nil {
		t.Fatal(err)
	}
	token, found, err := resolver.FindNativePushToken(t.Context(), "tenant-a", "user-a", "fcm")
	if err != nil || !found || token != "fcm-token" {
		t.Fatalf("token=%q found=%v err=%v", token, found, err)
	}
	if probe.tenantID != "tenant-a" || probe.object.Key != "device_registration" {
		t.Fatalf("tenant=%q object=%q", probe.tenantID, probe.object.Key)
	}
	wantFilters := map[string]any{"recipient_user": "user-a", "platform": "android", "status": "active"}
	if !reflect.DeepEqual(probe.query.Filters, wantFilters) || probe.query.AuthorizationMode != recordmodel.RecordQueryAuthorizationUnrestricted || probe.query.Pagination.WantsTotal() {
		t.Fatalf("query=%#v", probe.query)
	}
	if len(probe.query.Sort) != 2 || probe.query.Sort[0].Field != "updated_at" || probe.query.Sort[0].Direction != "desc" || probe.query.Sort[1].Field != recordmodel.IDField {
		t.Fatalf("sort=%#v", probe.query.Sort)
	}
}

func TestNotificationNativePushTargetResolverRejectsVisibleTokenField(t *testing.T) {
	_, err := newNotificationNativePushTargetResolver(&notificationNativePushRecordReaderProbe{}, []definitionmodel.ObjectSchema{notificationNativePushObject(false)}, []runtimeext.NotificationNativePushTargetDefinition{notificationNativePushDefinition()})
	if err == nil || !strings.Contains(err.Error(), "token field must be sensitive text") {
		t.Fatalf("error=%v", err)
	}
}

func TestNotificationNativePushTargetResolverReadsIntegrationWebPushSubscription(t *testing.T) {
	probe := &notificationWebPushProbe{values: []integrationsdk.WebPushSubscription{
		{SubscriptionID: "revoked", Status: "revoked"},
		{SubscriptionID: " pushsub-active ", Status: "active"},
	}}
	resolver, err := newNotificationNativePushTargetResolver(nil, nil, nil, probe)
	if err != nil {
		t.Fatal(err)
	}
	token, found, err := resolver.FindNativePushToken(t.Context(), "tenant-a", "user-a", "web_push")
	if err != nil || !found || token != "pushsub-active" {
		t.Fatalf("token=%q found=%v err=%v", token, found, err)
	}
	if probe.tenantID != "tenant-a" || probe.userID != "user-a" {
		t.Fatalf("tenant=%q user=%q", probe.tenantID, probe.userID)
	}
}

func TestNotificationSDKOutboxPayloadCompilesNativePushContract(t *testing.T) {
	payload, err := notificationSDKOutboxPayload(contract.RenderedNotification{
		Channel: "native_push", Provider: "fcm", Recipients: []string{"device-token"}, Title: "Safety alert", Text: "Please confirm",
		TemplateKey: "safety.alert.fcm", TemplateVersion: 1, TemplateLocale: "en-US", TemplateContentHash: "content", VariablesHash: "variables",
		Metadata: map[string]any{"notification_event_id": "event-a", "notification_channel_plan_id": "plan-a", "dedupe_key": "event-a:user-a:fcm"},
	}, "Facility Ops")
	if err != nil {
		t.Fatal(err)
	}
	if payload["device_token"] != "device-token" || payload["title"] != "Safety alert" || payload["body"] != "Please confirm" || payload["priority"] != "high" || payload["collapse_key"] != "event-a:user-a:fcm" {
		t.Fatalf("payload=%#v", payload)
	}
	data, ok := payload["data"].(map[string]string)
	if !ok || !reflect.DeepEqual(data, map[string]string{"notification_event_id": "event-a", "notification_channel_plan_id": "plan-a"}) {
		t.Fatalf("data=%#v", payload["data"])
	}
}

func TestNotificationSDKOutboxPayloadCompilesWebPushContract(t *testing.T) {
	payload, err := notificationSDKOutboxPayload(contract.RenderedNotification{
		Channel: "native_push", Provider: "web_push", Recipients: []string{"pushsub-a"}, Title: "Run completed", Text: "The coding run is ready.",
		Actions:     []contract.NotificationTemplateAction{{Label: "Open", URL: "/engineer/sessions/session-a"}},
		TemplateKey: "code.run.completed.web_push", TemplateVersion: 1, TemplateLocale: "en-US", TemplateContentHash: "content", VariablesHash: "variables",
		Metadata: map[string]any{"notification_event_id": "event-a"},
	}, "Domainry")
	if err != nil {
		t.Fatal(err)
	}
	if payload["subscription_id"] != "pushsub-a" || payload["device_token"] != nil {
		t.Fatalf("payload=%#v", payload)
	}
	push, ok := payload["payload"].(map[string]any)
	if !ok || push["title"] != "Run completed" || push["body"] != "The coding run is ready." || push["url"] != "/engineer/sessions/session-a" {
		t.Fatalf("Web Push payload=%#v", payload["payload"])
	}
}

func notificationNativePushDefinition() runtimeext.NotificationNativePushTargetDefinition {
	return runtimeext.NotificationNativePushTargetDefinition{
		Key: "mobile_device", ObjectKey: "device_registration", RecipientUserField: "recipient_user",
		PlatformField: "platform", TokenField: "push_token", StatusField: "status", ActiveStatus: "active", UpdatedAtField: "updated_at",
	}
}

func notificationNativePushObject(sensitive bool) definitionmodel.ObjectSchema {
	return definitionmodel.ObjectSchema{Key: "device_registration", Fields: []definitionmodel.FieldSchema{
		{Key: "recipient_user", Type: "user"},
		{Key: "platform", Type: "select", Validation: definitionmodel.FieldValidation{Options: []string{"android", "ios"}}},
		{Key: "push_token", Type: "text", Sensitive: sensitive},
		{Key: "status", Type: "select", Validation: definitionmodel.FieldValidation{Options: []string{"active", "revoked"}}},
		{Key: "updated_at", Type: "datetime"},
	}}
}
