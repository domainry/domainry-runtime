package runtime

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	identitysdk "github.com/domainry/domainry-identity-sdk"
	notificationsdk "github.com/domainry/domainry-notification-sdk"
	"github.com/domainry/domainry-notification-sdk/contract"
	"github.com/domainry/domainry-notification-sdk/modulehost"
	notificationmodule "github.com/domainry/domainry-notification/module"
	persistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

const (
	approvalTenant    = "tenant-primary"
	approvalRecipient = "buyer"
	approvalEvent     = "purchase.approved"
)

// Only the identity directory and clock are controlled by the test. Notification
// owns the catalog, deduplication, migrations, processor and mailbox queries.
type approvalClock struct {
	mu  sync.RWMutex
	now time.Time
}

func (c *approvalClock) Now() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.now
}
func (c *approvalClock) advance(elapsed time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(elapsed)
}

type approvalDirectory struct{ runtimeIdentityProjectionStub }

func (approvalDirectory) FindUser(_ context.Context, q identitysdk.UserLookup) (identitysdk.User, bool, error) {
	if q.UserID != approvalRecipient {
		return identitysdk.User{}, false, nil
	}
	return identitysdk.User{UserID: approvalRecipient, Locale: "en-US", Timezone: "UTC"}, true, nil
}

type mailboxIdentity struct {
	runtimeIdentityBindingStub
	clock *approvalClock
}

func (i mailboxIdentity) Tokens() identitysdk.TokenVerifier          { return mailboxToken{clock: i.clock} }
func (i mailboxIdentity) Authentication() identitysdk.Authentication { return mailboxSession{} }
func (i mailboxIdentity) Authorization() identitysdk.Authorization {
	return mailboxAccess{clock: i.clock}
}
func (i mailboxIdentity) Projection() identitysdk.Projection { return approvalDirectory{} }

type mailboxToken struct{ clock *approvalClock }

func (v mailboxToken) Verify(_ context.Context, request identitysdk.VerifyTokenRequest) (identitysdk.VerifiedToken, error) {
	if request.AccessToken != "buyer-session" {
		return identitysdk.VerifiedToken{}, fmt.Errorf("unknown mailbox session")
	}
	now := v.clock.Now()
	return identitysdk.VerifiedToken{Issuer: "test", Audience: "runtime", TenantID: approvalTenant, SubjectID: approvalRecipient, TokenID: request.AccessToken, AuthorizationRevision: "buyer-rev", IssuedAt: now.Add(-time.Minute).Unix(), ExpiresAt: now.Add(time.Hour).Unix()}, nil
}

type mailboxSession struct {
	runtimeIdentityAuthenticationStub
}

func (mailboxSession) CurrentSession(_ context.Context, request identitysdk.CurrentSessionRequest) (identitysdk.SessionView, error) {
	if request.AccessToken != "buyer-session" {
		return identitysdk.SessionView{}, fmt.Errorf("unknown mailbox session")
	}
	return identitysdk.SessionView{TenantID: approvalTenant, SubjectID: approvalRecipient, AuthorizationRevision: "buyer-rev", User: identitysdk.User{UserID: approvalRecipient}}, nil
}

type mailboxAccess struct {
	runtimeIdentityAuthorizationStub
	clock *approvalClock
}

func (a mailboxAccess) ResolveAccess(_ context.Context, request identitysdk.AccessBundleRequest) (identitysdk.AccessBundle, error) {
	if request.Identity.AccessToken != "buyer-session" {
		return identitysdk.AccessBundle{}, fmt.Errorf("unknown mailbox session")
	}
	return identitysdk.AccessBundle{
		ContractVersion: identitysdk.CurrentPolicyBundleVersion, AuthorizationRevision: "buyer-rev", ExpiresAt: a.clock.Now().Add(time.Hour),
		Subject:        identitysdk.Subject{TenantID: approvalTenant, SubjectID: approvalRecipient},
		FunctionGrants: []identitysdk.FunctionGrant{{Resource: "notification.inbox", Action: "list", Effect: identitysdk.EffectAllow}},
		DataPolicies:   []identitysdk.DataPolicy{{Key: "notification.inbox.list", Resource: "notification.inbox", Action: "list", Effect: identitysdk.EffectAllow, DataScopes: []identitysdk.DataScope{identitysdk.DataScopeAll}}},
	}, nil
}

func purchaseApprovalEvent() contract.NotificationEventType {
	return contract.NotificationEventType{
		Key: approvalEvent, Source: "purchase", Category: "approvals", DefaultSeverity: "info", MandatoryInApp: true,
		TemplateKey: "purchase.approved.in_app", DefaultLocale: "en-US", Version: 1, Status: "published",
		Locales:   map[string]contract.NotificationInboxEventTypeContent{"en-US": {Title: "Purchase approved", Body: "Approved {{amount}}."}},
		Variables: []contract.NotificationTemplateVariable{{Key: "amount", Type: "text", Required: true}},
	}
}

type approvalReceiver struct {
	store   *persistence.RuntimeStore
	clock   *approvalClock
	module  notificationsdk.Binding
	workers notificationsdk.LocalWorkers
}

func openApprovalReceiver(t *testing.T) approvalReceiver {
	t.Helper()
	ctx := t.Context()
	store, err := persistence.OpenContext(ctx, config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "approval.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.EnsureRuntimeSchema(ctx); err != nil {
		t.Fatal(err)
	}
	clock := &approvalClock{now: time.Now().UTC().Truncate(time.Millisecond)}
	catalog, err := notificationSDKCatalog("en-US", nil, []contract.NotificationEventType{purchaseApprovalEvent()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	host := notificationSDKModuleHost{
		store: store, clock: clock, workerID: "inbox-worker", identity: mailboxIdentity{clock: clock}, catalog: catalog, projection: approvalDirectory{},
		delivery: &notificationSDKDeliveryGateway{}, validator: modulehost.DefaultProviderTemplateValidator{}, archives: &notificationSDKRetentionArchiveStore{},
	}
	binding, err := notificationmodule.NewFactory(notificationmodule.Options{}).OpenModule(ctx, notificationsdk.ApplicationRef{TenantID: approvalTenant, ApplicationKey: "runtime"}, host)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = binding.Close(context.Background()) })
	workers, local := binding.LocalWorkers()
	if !local || workers == nil {
		t.Fatal("inbox worker unavailable")
	}
	return approvalReceiver{store: store, clock: clock, module: binding, workers: workers}
}

func (r approvalReceiver) inbox(t *testing.T) []contract.NotificationInboxItem {
	t.Helper()
	page, err := r.module.Inbox().List(t.Context(), notificationsdk.UserAuthority{AccessToken: "buyer-session"}, contract.NotificationInboxQuery{Scope: contract.NotificationInboxScopeMine}, "")
	if err != nil || page.HasMore {
		t.Fatalf("mailbox: hasMore=%v err=%v", page.HasMore, err)
	}
	return page.Items
}

func TestApprovalNotificationReceiver(t *testing.T) {
	r := openApprovalReceiver(t)
	intent := contract.NotificationIntent{TenantID: approvalTenant, SourceEventID: "purchase-1:approved", EventType: approvalEvent, SubjectType: "purchase", SubjectID: "purchase-1", SubjectVersion: "1", DedupeKey: "purchase-1:approved", OccurredAt: r.clock.Now().Format(time.RFC3339Nano), RecipientUserIDs: []string{approvalRecipient}, Variables: map[string]any{"amount": "42.00"}}
	for i := range 2 {
		event, created, err := r.module.Publisher().PublishIntent(t.Context(), intent)
		if err != nil || event.EventID == "" || created != (i == 0) {
			t.Fatalf("publish %d: created=%v id=%s err=%v", i, created, event.EventID, err)
		}
	}
	if count, err := r.workers.ProcessDueInboxEvents(t.Context(), 10); err != nil || count != 1 {
		t.Fatalf("inbox processing: %d, %v", count, err)
	}
	if items := r.inbox(t); len(items) != 1 || items[0].Body != "Approved 42.00." {
		t.Fatalf("items: %+v", items)
	}
}
