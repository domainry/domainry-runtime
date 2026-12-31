package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	workerplatform "github.com/domainry/domainry-foundation/worker"
	identityprincipal "github.com/domainry/domainry-identity-sdk/authorization/principal"
	"github.com/domainry/domainry-runtime/runtime/platform/productbrand"
)

const DevIntegrationSecret = "dev-generated-integration-secret-change-me"
const DevAuditExportTokenKey = "dev-generated-audit-export-token-change-me"

type Config struct {
	RuntimeVersion string
	// RuntimeInstanceID is the stable Runtime/application scope shared by replicas.
	RuntimeInstanceID string
	// RuntimeWorkerID is the unique process identity used for leases and instance drain.
	RuntimeWorkerID                        string
	ProductBrandName                       string
	Environment                            string
	LogLevel                               string
	LogEncoding                            string
	LogConsole                             bool
	LogDirectory                           string
	LogMaxFileSizeMB                       int
	LogRetentionDays                       int
	LogMaxTotalSizeMB                      int
	LogDiagnosticEnabled                   bool
	LogDiagnosticFeatures                  []string
	LogHTTPContent                         bool
	LogSQLStatement                        bool
	LogContentMaxBytes                     int
	LogDiagnosticPolicyFile                string
	AppLocale                              string
	HTTPBindHost                           string
	Port                                   string
	HTTPUnifiedListener                    bool
	HTTPPublicAddr                         string
	HTTPManagementAddr                     string
	HTTPOpsAddr                            string
	HTTPOpsAllowPublicBindBreakGlass       bool
	HTTPOpsPublicBindBreakGlassReason      string
	HTTPReadHeaderTimeout                  time.Duration
	HTTPReadTimeout                        time.Duration
	HTTPWriteTimeout                       time.Duration
	HTTPIdleTimeout                        time.Duration
	HTTPShutdownTimeout                    time.Duration
	HTTPMaxJSONBodyBytes                   int
	HTTPMaxHeaderBytes                     int
	HTTPPublicMaxJSONBodyBytes             int
	HTTPManagementMaxJSONBodyBytes         int
	HTTPOpsMaxJSONBodyBytes                int
	HTTPPublicRequestTimeout               time.Duration
	HTTPManagementRequestTimeout           time.Duration
	HTTPOpsRequestTimeout                  time.Duration
	HTTPPublicRateLimitPerMinute           int
	HTTPManagementRateLimitPerMinute       int
	HTTPOpsRateLimitPerMinute              int
	HTTPAPIKeyRateLimitPerMinute           int
	RateLimitBackend                       string
	RateLimitRedisURL                      string
	RateLimitRedisCACertFile               string
	RateLimitRedisPrefix                   string
	RateLimitRedisConnectTimeout           time.Duration
	PrincipalCacheBackend                  string
	PrincipalCacheTTL                      time.Duration
	PrincipalCacheRedisURL                 string
	PrincipalCacheRedisCACertFile          string
	PrincipalCacheRedisPrefix              string
	PrincipalCacheRedisConnectTimeout      time.Duration
	PrincipalCacheRedisCluster             bool
	CapacityGlobalInFlight                 int
	CapacityTenantInFlight                 int
	CapacityUseCaseInFlight                int
	CapacityRetryInFlight                  int
	CapacityGlobalRatePerMinute            int
	CapacityTenantRatePerMinute            int
	CapacityUseCaseRatePerMinute           int
	CapacityMaxTenantStates                int
	CapacityMaxUseCaseStates               int
	CapacityTenantStateTTL                 time.Duration
	CapacityRequestTimeout                 time.Duration
	CapacityDegradedRatio                  float64
	CapacityRecoveryRatio                  float64
	CapacityRetryAfter                     time.Duration
	CapacityConnectorGlobalInFlight        int
	CapacityConnectorTenantInFlight        int
	CapacityConnectorProviderInFlight      int
	CapacityConnectorGlobalRatePerMinute   int
	CapacityConnectorTenantRatePerMinute   int
	CapacityConnectorProviderRatePerMinute int
	CapacityQueueDepthThreshold            int
	CapacityQueueOldestAgeThreshold        time.Duration
	BusinessEventReplayLimit               int
	BusinessEventSubscriberBuffer          int
	BusinessEventGlobalConnections         int
	BusinessEventTenantConnections         int
	BusinessEventPrincipalConnections      int
	BusinessEventHeartbeatInterval         time.Duration
	BusinessEventRetryInterval             time.Duration
	TelemetryExporter                      string
	TelemetryEndpoint                      string
	TelemetryHeaders                       map[string]string
	TelemetryInsecure                      bool
	TelemetrySampleRatio                   float64
	TelemetryExportTimeout                 time.Duration
	HealthCheckTimeout                     time.Duration
	DatabaseDriver                         string
	DatabaseURL                            string
	DatabaseDSN                            string
	DatabaseMigrationDSN                   string
	DatabaseMigrationMode                  string
	DatabaseMinSchemaVersion               string
	DatabaseMaxSchemaVersion               string
	DatabaseConnectionMode                 string
	DatabaseSchema                         string
	DatabaseMaxOpenConns                   int
	DatabaseMaxIdleConns                   int
	DatabaseMaxConnections                 int
	DatabaseReservedConnections            int
	RuntimeReplicaCount                    int
	DatabaseConnMaxLifetime                time.Duration
	DatabaseConnMaxIdleTime                time.Duration
	DatabaseConnectTimeout                 time.Duration
	DatabaseStatementTimeout               time.Duration
	DatabaseLockTimeout                    time.Duration
	DatabaseSSLRootCert                    string
	DBPath                                 string
	MigrationDir                           string
	MigrationSQL                           string
	MigrationBackupDir                     string
	MigrationBackupEvidencePath            string
	MigrationBackupLastSuccessAt           string
	MigrationRestoreDrillSuccessAt         string
	MigrationOperator                      string
	MigrationInstanceID                    string
	// TenantProvisionFailurePoint is a process-start acceptance control.
	// Project, file, and remote configuration sources cannot set it.
	TenantProvisionFailurePoint           string
	RuntimeTenantProvisionClientID        string
	RuntimeTenantProvisionSigningSecret   string
	AuthDefaultPassword                   string
	AuthInitialCredentialRotationRequired bool
	InitialTenantRequestID                string
	InitialTenantCode                     string
	InitialTenantName                     string
	InitialTenantAdminLoginID             string
	InitialTenantAdminName                string
	InitialTenantApplicationBootstrapJSON string
	InitialTenantCredentialFile           string
	// InstallationAdministratorBootstrapEnabled is an explicit process-start
	// control. It is off by default and is never accepted from project, file,
	// or remote configuration sources.
	InstallationAdministratorBootstrapEnabled       bool
	InstallationAdministratorRequestID              string
	InstallationAdministratorLoginID                string
	InstallationAdministratorName                   string
	InstallationAdministratorCredentialFile         string
	UploadDir                                       string
	CORSAllowedOrigins                              []string
	HTTPPublicOrigins                               []string
	HTTPManagementOrigins                           []string
	HTTPOpsOrigins                                  []string
	HTTPTrustedProxyCIDRs                           []string
	RuntimeAllowDevIdentityHeaders                  bool
	AuditExportTokenKey                             string
	IdentityRedirectURLs                            []string
	ExternalIdentityInstallationTenantID            string
	IdentityTenantID                                string
	IdentityAudience                                string
	NotificationTenantID                            string
	NotificationApplicationKey                      string
	LedgerSigningKey                                string `json:"-"`
	IntegrationSecretKey                            string
	IntegrationActiveKeyID                          string
	IntegrationDecryptOnlyKeys                      map[string]string
	IntegrationHealthAlertsEnabled                  bool
	IntegrationHealthAlertPollInterval              time.Duration
	IntegrationHealthReadyDueLimit                  int
	IntegrationHealthFailedDueLimit                 int
	IntegrationHealthExpiredLeaseLimit              int
	IntegrationHealthDeadLetterLimit                int
	IntegrationHealthGoogleHTTP429HourLimit         int
	IntegrationHealthGoogleGmailRateLimitHourLimit  int
	IntegrationHealthFeishuRateLimitHourLimit       int
	IntegrationHealthGoogleGmailHistoryGapHourLimit int
	IntegrationHealthGoogleQuotaUsedPercentLimit    int
	IntegrationHealthQueueOldestAgeLimit            time.Duration
	IntegrationHealthGooglePushDelayLimit           time.Duration
	IntegrationHealthGoogleSyncDelayLimit           time.Duration
	WorkerPollInterval                              time.Duration
	WorkerBatchSize                                 int
	WorkerConcurrencyLimit                          int
	WorkerLeaseTTL                                  time.Duration
	SchedulerEnabled                                bool
	SchedulerPollInterval                           time.Duration
	SchedulerBatchSize                              int
	SchedulerLeaseTTL                               time.Duration
	SchedulerMaxCatchupWindows                      int
	RecordTimerEnabled                              bool
	RecordTimerPollInterval                         time.Duration
	RecordTimerBatchSize                            int
	RecordTimerLeaseTTL                             time.Duration
}

func FromEnv() Config {
	environment := env("APP_ENV", "development")
	workerPollDefault := 500 * time.Millisecond
	schedulerPollDefault := 500 * time.Millisecond
	recordTimerPollDefault := 500 * time.Millisecond
	switch strings.ToLower(strings.TrimSpace(environment)) {
	case "production":
		workerPollDefault = 30 * time.Second
		schedulerPollDefault = 30 * time.Second
		recordTimerPollDefault = 30 * time.Second
	}
	return Config{
		RuntimeVersion:                                  env("DOMAINRY_RUNTIME_VERSION", "dev"),
		RuntimeInstanceID:                               strings.TrimSpace(os.Getenv("RUNTIME_INSTANCE_ID")),
		RuntimeWorkerID:                                 strings.TrimSpace(os.Getenv("DOMAINRY_INSTANCE_ID")),
		ProductBrandName:                                productbrand.NameFromEnvironment(),
		Environment:                                     environment,
		LogLevel:                                        env("LOG_LEVEL", "info"),
		LogEncoding:                                     env("LOG_ENCODING", "json"),
		LogConsole:                                      boolEnv("LOG_CONSOLE", true),
		LogDirectory:                                    strings.TrimSpace(os.Getenv("LOG_DIRECTORY")),
		LogMaxFileSizeMB:                                intEnv("LOG_MAX_FILE_SIZE_MB", 100),
		LogRetentionDays:                                intEnv("LOG_RETENTION_DAYS", 30),
		LogMaxTotalSizeMB:                               intEnv("LOG_MAX_TOTAL_SIZE_MB", 2048),
		LogDiagnosticEnabled:                            boolEnv("LOG_DIAGNOSTIC_ENABLED", true),
		LogDiagnosticFeatures:                           csvEnv("LOG_DIAGNOSTIC_FEATURES", []string{"http_server", "http_client", "sql", "redis", "object_store", "smtp", "mqtt", "filesystem", "process", "scanner"}),
		LogHTTPContent:                                  boolEnv("LOG_HTTP_CONTENT", true),
		LogSQLStatement:                                 boolEnv("LOG_SQL_STATEMENT", true),
		LogContentMaxBytes:                              intEnv("LOG_CONTENT_MAX_BYTES", 16<<10),
		LogDiagnosticPolicyFile:                         strings.TrimSpace(os.Getenv("LOG_DIAGNOSTIC_POLICY_FILE")),
		AppLocale:                                       env("APP_LOCALE", "en-US"),
		HTTPBindHost:                                    strings.TrimSpace(os.Getenv("HTTP_BIND_HOST")),
		Port:                                            env("PORT", "8081"),
		HTTPUnifiedListener:                             boolEnv("HTTP_UNIFIED_LISTENER", false),
		HTTPPublicAddr:                                  strings.TrimSpace(os.Getenv("HTTP_PUBLIC_ADDR")),
		HTTPManagementAddr:                              strings.TrimSpace(os.Getenv("HTTP_MANAGEMENT_ADDR")),
		HTTPOpsAddr:                                     strings.TrimSpace(os.Getenv("HTTP_OPS_ADDR")),
		HTTPOpsAllowPublicBindBreakGlass:                boolEnv("HTTP_OPS_ALLOW_PUBLIC_BIND_BREAK_GLASS", false),
		HTTPOpsPublicBindBreakGlassReason:               strings.TrimSpace(os.Getenv("HTTP_OPS_PUBLIC_BIND_BREAK_GLASS_REASON")),
		HTTPReadHeaderTimeout:                           durationEnv("HTTP_READ_HEADER_TIMEOUT", 5*time.Second),
		HTTPReadTimeout:                                 durationEnv("HTTP_READ_TIMEOUT", 30*time.Second),
		HTTPWriteTimeout:                                durationEnv("HTTP_WRITE_TIMEOUT", 2*time.Minute),
		HTTPIdleTimeout:                                 durationEnv("HTTP_IDLE_TIMEOUT", time.Minute),
		HTTPShutdownTimeout:                             durationEnv("HTTP_SHUTDOWN_TIMEOUT", 10*time.Second),
		HTTPMaxJSONBodyBytes:                            intEnv("HTTP_MAX_JSON_BODY_BYTES", 2<<20),
		HTTPMaxHeaderBytes:                              intEnv("HTTP_MAX_HEADER_BYTES", 1<<20),
		HTTPPublicMaxJSONBodyBytes:                      intEnv("HTTP_PUBLIC_MAX_JSON_BODY_BYTES", 2<<20),
		HTTPManagementMaxJSONBodyBytes:                  intEnv("HTTP_MANAGEMENT_MAX_JSON_BODY_BYTES", 2<<20),
		HTTPOpsMaxJSONBodyBytes:                         intEnv("HTTP_OPS_MAX_JSON_BODY_BYTES", 1<<20),
		HTTPPublicRequestTimeout:                        durationEnv("HTTP_PUBLIC_REQUEST_TIMEOUT", 30*time.Second),
		HTTPManagementRequestTimeout:                    durationEnv("HTTP_MANAGEMENT_REQUEST_TIMEOUT", 30*time.Second),
		HTTPOpsRequestTimeout:                           durationEnv("HTTP_OPS_REQUEST_TIMEOUT", 15*time.Second),
		HTTPPublicRateLimitPerMinute:                    intEnv("HTTP_PUBLIC_RATE_LIMIT_PER_MINUTE", 6000),
		HTTPManagementRateLimitPerMinute:                intEnv("HTTP_MANAGEMENT_RATE_LIMIT_PER_MINUTE", 3000),
		HTTPOpsRateLimitPerMinute:                       intEnv("HTTP_OPS_RATE_LIMIT_PER_MINUTE", 1200),
		HTTPAPIKeyRateLimitPerMinute:                    intEnv("HTTP_API_KEY_RATE_LIMIT_PER_MINUTE", 600),
		RateLimitBackend:                                env("RATE_LIMIT_BACKEND", "database"),
		RateLimitRedisURL:                               strings.TrimSpace(os.Getenv("RATE_LIMIT_REDIS_URL")),
		RateLimitRedisCACertFile:                        strings.TrimSpace(os.Getenv("RATE_LIMIT_REDIS_CA_CERT_FILE")),
		RateLimitRedisPrefix:                            env("RATE_LIMIT_REDIS_PREFIX", "domainry:ratelimit:v1:"),
		RateLimitRedisConnectTimeout:                    durationEnv("RATE_LIMIT_REDIS_CONNECT_TIMEOUT", 2*time.Second),
		PrincipalCacheBackend:                           env("PRINCIPAL_CACHE_BACKEND", "local"),
		PrincipalCacheTTL:                               durationEnv("PRINCIPAL_CACHE_TTL", identityprincipal.DefaultMaxCacheTTL),
		PrincipalCacheRedisURL:                          strings.TrimSpace(os.Getenv("PRINCIPAL_CACHE_REDIS_URL")),
		PrincipalCacheRedisCACertFile:                   strings.TrimSpace(os.Getenv("PRINCIPAL_CACHE_REDIS_CA_CERT_FILE")),
		PrincipalCacheRedisPrefix:                       env("PRINCIPAL_CACHE_REDIS_PREFIX", "domainry:identity:principal:v2:"),
		PrincipalCacheRedisConnectTimeout:               durationEnv("PRINCIPAL_CACHE_REDIS_CONNECT_TIMEOUT", 2*time.Second),
		PrincipalCacheRedisCluster:                      boolEnv("PRINCIPAL_CACHE_REDIS_CLUSTER", false),
		CapacityGlobalInFlight:                          intEnv("CAPACITY_GLOBAL_IN_FLIGHT", 256),
		CapacityTenantInFlight:                          intEnv("CAPACITY_TENANT_IN_FLIGHT", 32),
		CapacityUseCaseInFlight:                         intEnv("CAPACITY_USE_CASE_IN_FLIGHT", 64),
		CapacityRetryInFlight:                           intEnv("CAPACITY_RETRY_IN_FLIGHT", 16),
		CapacityGlobalRatePerMinute:                     intEnv("CAPACITY_GLOBAL_RATE_PER_MINUTE", 6000),
		CapacityTenantRatePerMinute:                     intEnv("CAPACITY_TENANT_RATE_PER_MINUTE", 600),
		CapacityUseCaseRatePerMinute:                    intEnv("CAPACITY_USE_CASE_RATE_PER_MINUTE", 1200),
		CapacityMaxTenantStates:                         intEnv("CAPACITY_MAX_TENANT_STATES", 10_000),
		CapacityMaxUseCaseStates:                        intEnv("CAPACITY_MAX_USE_CASE_STATES", 1024),
		CapacityTenantStateTTL:                          durationEnv("CAPACITY_TENANT_STATE_TTL", 30*time.Minute),
		CapacityRequestTimeout:                          durationEnv("CAPACITY_REQUEST_TIMEOUT", 30*time.Second),
		CapacityDegradedRatio:                           floatEnv("CAPACITY_DEGRADED_RATIO", .8),
		CapacityRecoveryRatio:                           floatEnv("CAPACITY_RECOVERY_RATIO", .6),
		CapacityRetryAfter:                              durationEnv("CAPACITY_RETRY_AFTER", 2*time.Second),
		CapacityConnectorGlobalInFlight:                 intEnv("CAPACITY_CONNECTOR_GLOBAL_IN_FLIGHT", 64),
		CapacityConnectorTenantInFlight:                 intEnv("CAPACITY_CONNECTOR_TENANT_IN_FLIGHT", 16),
		CapacityConnectorProviderInFlight:               intEnv("CAPACITY_CONNECTOR_PROVIDER_IN_FLIGHT", 8),
		CapacityConnectorGlobalRatePerMinute:            intEnv("CAPACITY_CONNECTOR_GLOBAL_RATE_PER_MINUTE", 1200),
		CapacityConnectorTenantRatePerMinute:            intEnv("CAPACITY_CONNECTOR_TENANT_RATE_PER_MINUTE", 300),
		CapacityConnectorProviderRatePerMinute:          intEnv("CAPACITY_CONNECTOR_PROVIDER_RATE_PER_MINUTE", 600),
		CapacityQueueDepthThreshold:                     intEnv("CAPACITY_QUEUE_DEPTH_THRESHOLD", 200),
		CapacityQueueOldestAgeThreshold:                 durationEnv("CAPACITY_QUEUE_OLDEST_AGE_THRESHOLD", 5*time.Minute),
		BusinessEventReplayLimit:                        intEnv("BUSINESS_EVENT_REPLAY_LIMIT", 256),
		BusinessEventSubscriberBuffer:                   intEnv("BUSINESS_EVENT_SUBSCRIBER_BUFFER", 32),
		BusinessEventGlobalConnections:                  intEnv("BUSINESS_EVENT_GLOBAL_CONNECTIONS", 512),
		BusinessEventTenantConnections:                  intEnv("BUSINESS_EVENT_TENANT_CONNECTIONS", 64),
		BusinessEventPrincipalConnections:               intEnv("BUSINESS_EVENT_PRINCIPAL_CONNECTIONS", 8),
		BusinessEventHeartbeatInterval:                  durationEnv("BUSINESS_EVENT_HEARTBEAT_INTERVAL", 15*time.Second),
		BusinessEventRetryInterval:                      durationEnv("BUSINESS_EVENT_RETRY_INTERVAL", 3*time.Second),
		TelemetryExporter:                               env("TELEMETRY_EXPORTER", env("OTEL_TRACES_EXPORTER", "none")),
		TelemetryEndpoint:                               strings.TrimSpace(env("TELEMETRY_ENDPOINT", os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"))),
		TelemetryHeaders:                                keyValueEnv("TELEMETRY_HEADERS", os.Getenv("OTEL_EXPORTER_OTLP_HEADERS")),
		TelemetryInsecure:                               boolEnv("TELEMETRY_INSECURE", false),
		TelemetrySampleRatio:                            floatEnv("TELEMETRY_SAMPLE_RATIO", 1),
		TelemetryExportTimeout:                          durationEnv("TELEMETRY_EXPORT_TIMEOUT", 5*time.Second),
		HealthCheckTimeout:                              durationEnv("HEALTH_CHECK_TIMEOUT", 2*time.Second),
		DatabaseDriver:                                  env("DATABASE_DRIVER", "sqlite"),
		DatabaseURL:                                     strings.TrimSpace(os.Getenv("DATABASE_URL")),
		DatabaseDSN:                                     env("DATABASE_DSN", ""),
		DatabaseMigrationDSN:                            strings.TrimSpace(os.Getenv("DATABASE_MIGRATION_DSN")),
		DatabaseMigrationMode:                           databaseMigrationModeEnv(environment),
		DatabaseMinSchemaVersion:                        strings.TrimSpace(os.Getenv("DATABASE_MIN_SCHEMA_VERSION")),
		DatabaseMaxSchemaVersion:                        strings.TrimSpace(os.Getenv("DATABASE_MAX_SCHEMA_VERSION")),
		DatabaseConnectionMode:                          strings.TrimSpace(os.Getenv("DATABASE_CONNECTION_MODE")),
		DatabaseSchema:                                  strings.TrimSpace(os.Getenv("DATABASE_SCHEMA")),
		DatabaseMaxOpenConns:                            intEnv("DATABASE_MAX_OPEN_CONNS", 10),
		DatabaseMaxIdleConns:                            intEnv("DATABASE_MAX_IDLE_CONNS", 5),
		DatabaseMaxConnections:                          intEnv("DATABASE_MAX_CONNECTIONS", 0),
		DatabaseReservedConnections:                     intEnv("DATABASE_RESERVED_CONNECTIONS", 0),
		RuntimeReplicaCount:                             intEnv("RUNTIME_REPLICA_COUNT", 1),
		DatabaseConnMaxLifetime:                         durationEnv("DATABASE_CONN_MAX_LIFETIME", 30*time.Minute),
		DatabaseConnMaxIdleTime:                         durationEnv("DATABASE_CONN_MAX_IDLE_TIME", 5*time.Minute),
		DatabaseConnectTimeout:                          durationEnv("DATABASE_CONNECT_TIMEOUT", 10*time.Second),
		DatabaseStatementTimeout:                        durationEnv("DATABASE_STATEMENT_TIMEOUT", 30*time.Second),
		DatabaseLockTimeout:                             durationEnv("DATABASE_LOCK_TIMEOUT", 5*time.Second),
		DatabaseSSLRootCert:                             strings.TrimSpace(os.Getenv("DATABASE_SSL_ROOT_CERT")),
		DBPath:                                          env("APP_DB_PATH", "../data/runtime.db"),
		MigrationDir:                                    env("MIGRATION_DIR", "../migrations"),
		MigrationSQL:                                    strings.TrimSpace(os.Getenv("MIGRATION_SQL")),
		MigrationBackupDir:                              env("MIGRATION_BACKUP_DIR", "../data/migration-backups"),
		MigrationBackupEvidencePath:                     strings.TrimSpace(os.Getenv("MIGRATION_BACKUP_EVIDENCE_PATH")),
		MigrationBackupLastSuccessAt:                    strings.TrimSpace(os.Getenv("MIGRATION_BACKUP_LAST_SUCCESS_AT")),
		MigrationRestoreDrillSuccessAt:                  strings.TrimSpace(os.Getenv("MIGRATION_RESTORE_DRILL_LAST_SUCCESS_AT")),
		MigrationOperator:                               env("MIGRATION_OPERATOR", "runtime"),
		MigrationInstanceID:                             strings.TrimSpace(os.Getenv("MIGRATION_INSTANCE_ID")),
		TenantProvisionFailurePoint:                     strings.TrimSpace(os.Getenv("TENANT_PROVISION_FAILURE_POINT")),
		RuntimeTenantProvisionClientID:                  strings.TrimSpace(os.Getenv("RUNTIME_TENANT_PROVISION_CLIENT_ID")),
		RuntimeTenantProvisionSigningSecret:             os.Getenv("RUNTIME_TENANT_PROVISION_SIGNING_SECRET"),
		AuthDefaultPassword:                             strings.TrimSpace(os.Getenv("AUTH_DEFAULT_PASSWORD")),
		AuthInitialCredentialRotationRequired:           boolEnv("AUTH_INITIAL_CREDENTIAL_ROTATION_REQUIRED", true),
		InitialTenantRequestID:                          env("INITIAL_TENANT_REQUEST_ID", "initial-tenant"),
		InitialTenantCode:                               strings.TrimSpace(os.Getenv("INITIAL_TENANT_CODE")),
		InitialTenantName:                               strings.TrimSpace(os.Getenv("INITIAL_TENANT_NAME")),
		InitialTenantAdminLoginID:                       strings.TrimSpace(os.Getenv("INITIAL_TENANT_ADMIN_LOGIN_ID")),
		InitialTenantAdminName:                          strings.TrimSpace(os.Getenv("INITIAL_TENANT_ADMIN_NAME")),
		InitialTenantApplicationBootstrapJSON:           env("INITIAL_TENANT_APPLICATION_BOOTSTRAP_JSON", `{}`),
		InitialTenantCredentialFile:                     strings.TrimSpace(os.Getenv("INITIAL_TENANT_CREDENTIAL_FILE")),
		InstallationAdministratorBootstrapEnabled:       boolEnv("INSTALLATION_ADMINISTRATOR_BOOTSTRAP_ENABLED", false),
		InstallationAdministratorRequestID:              strings.TrimSpace(os.Getenv("INSTALLATION_ADMINISTRATOR_REQUEST_ID")),
		InstallationAdministratorLoginID:                strings.TrimSpace(os.Getenv("INSTALLATION_ADMINISTRATOR_LOGIN_ID")),
		InstallationAdministratorName:                   strings.TrimSpace(os.Getenv("INSTALLATION_ADMINISTRATOR_NAME")),
		InstallationAdministratorCredentialFile:         strings.TrimSpace(os.Getenv("INSTALLATION_ADMINISTRATOR_CREDENTIAL_FILE")),
		UploadDir:                                       env("UPLOAD_DIR", "../data/uploads"),
		CORSAllowedOrigins:                              csvEnv("CORS_ALLOWED_ORIGINS", []string{"*"}),
		HTTPPublicOrigins:                               csvEnv("HTTP_PUBLIC_ORIGINS", nil),
		HTTPManagementOrigins:                           csvEnv("HTTP_MANAGEMENT_ORIGINS", nil),
		HTTPOpsOrigins:                                  csvEnv("HTTP_OPS_ORIGINS", nil),
		HTTPTrustedProxyCIDRs:                           csvEnv("HTTP_TRUSTED_PROXY_CIDRS", nil),
		RuntimeAllowDevIdentityHeaders:                  boolEnv("RUNTIME_ALLOW_DEV_IDENTITY_HEADERS", false),
		AuditExportTokenKey:                             env("AUDIT_EXPORT_TOKEN_KEY", DevAuditExportTokenKey),
		IdentityRedirectURLs:                            csvEnv("IDENTITY_REDIRECT_URLS", []string{"http://localhost:3100/auth/callback"}),
		ExternalIdentityInstallationTenantID:            strings.TrimSpace(os.Getenv("EXTERNAL_IDENTITY_INSTALLATION_TENANT_ID")),
		IdentityTenantID:                                strings.TrimSpace(os.Getenv("IDENTITY_TENANT_ID")),
		IdentityAudience:                                env("IDENTITY_AUDIENCE", "domainry-runtime"),
		NotificationTenantID:                            strings.TrimSpace(os.Getenv("NOTIFICATION_TENANT_ID")),
		NotificationApplicationKey:                      env("NOTIFICATION_APPLICATION_KEY", "domainry-runtime"),
		LedgerSigningKey:                                strings.TrimSpace(os.Getenv("RUNTIME_LEDGER_SIGNING_KEY")),
		IntegrationSecretKey:                            env("INTEGRATION_SECRET_KEY", DevIntegrationSecret),
		IntegrationActiveKeyID:                          env("INTEGRATION_ACTIVE_KEY_ID", "dev-v1"),
		IntegrationDecryptOnlyKeys:                      keyMapEnv("INTEGRATION_DECRYPT_ONLY_KEYS"),
		IntegrationHealthAlertsEnabled:                  boolEnv("INTEGRATION_HEALTH_ALERTS_ENABLED", true),
		IntegrationHealthAlertPollInterval:              durationEnv("INTEGRATION_HEALTH_ALERT_POLL_INTERVAL", time.Minute),
		IntegrationHealthReadyDueLimit:                  intEnv("INTEGRATION_HEALTH_READY_DUE_LIMIT", 100),
		IntegrationHealthFailedDueLimit:                 intEnv("INTEGRATION_HEALTH_FAILED_DUE_LIMIT", 10),
		IntegrationHealthExpiredLeaseLimit:              intEnv("INTEGRATION_HEALTH_EXPIRED_LEASE_LIMIT", 0),
		IntegrationHealthDeadLetterLimit:                intEnv("INTEGRATION_HEALTH_DEAD_LETTER_LIMIT", 0),
		IntegrationHealthGoogleHTTP429HourLimit:         intEnv("INTEGRATION_HEALTH_GOOGLE_HTTP_429_HOUR_LIMIT", 20),
		IntegrationHealthGoogleGmailRateLimitHourLimit:  intEnv("INTEGRATION_HEALTH_GOOGLE_GMAIL_RATE_LIMIT_HOUR_LIMIT", 20),
		IntegrationHealthFeishuRateLimitHourLimit:       intEnv("INTEGRATION_HEALTH_FEISHU_RATE_LIMIT_HOUR_LIMIT", 20),
		IntegrationHealthGoogleGmailHistoryGapHourLimit: intEnv("INTEGRATION_HEALTH_GOOGLE_GMAIL_HISTORY_GAP_HOUR_LIMIT", 0),
		IntegrationHealthGoogleQuotaUsedPercentLimit:    intEnv("INTEGRATION_HEALTH_GOOGLE_QUOTA_USED_PERCENT_LIMIT", 80),
		IntegrationHealthQueueOldestAgeLimit:            durationEnv("INTEGRATION_HEALTH_QUEUE_OLDEST_AGE_LIMIT", 5*time.Minute),
		IntegrationHealthGooglePushDelayLimit:           durationEnv("INTEGRATION_HEALTH_GOOGLE_PUSH_DELAY_LIMIT", 5*time.Minute),
		IntegrationHealthGoogleSyncDelayLimit:           durationEnv("INTEGRATION_HEALTH_GOOGLE_SYNC_DELAY_LIMIT", 5*time.Minute),
		WorkerPollInterval:                              durationEnv("WORKER_POLL_INTERVAL", workerPollDefault),
		WorkerBatchSize:                                 intEnv("WORKER_BATCH_SIZE", 25),
		WorkerConcurrencyLimit:                          intEnv("WORKER_CONCURRENCY_LIMIT", workerplatform.DefaultConcurrencyLimit),
		WorkerLeaseTTL:                                  durationEnv("WORKER_LEASE_TTL", 5*time.Minute),
		SchedulerEnabled:                                boolEnv("SCHEDULER_ENABLED", true),
		SchedulerPollInterval:                           durationEnv("SCHEDULER_POLL_INTERVAL", schedulerPollDefault),
		SchedulerBatchSize:                              intEnv("SCHEDULER_BATCH_SIZE", 25),
		SchedulerLeaseTTL:                               durationEnv("SCHEDULER_LEASE_TTL", 5*time.Minute),
		SchedulerMaxCatchupWindows:                      intEnv("SCHEDULER_MAX_CATCHUP_WINDOWS", 1),
		RecordTimerEnabled:                              boolEnv("RECORD_TIMER_ENABLED", true),
		RecordTimerPollInterval:                         durationEnv("RECORD_TIMER_POLL_INTERVAL", recordTimerPollDefault),
		RecordTimerBatchSize:                            intEnv("RECORD_TIMER_BATCH_SIZE", 25),
		RecordTimerLeaseTTL:                             durationEnv("RECORD_TIMER_LEASE_TTL", 5*time.Minute),
	}
}

func (c Config) EffectiveProductBrandName() string {
	return productbrand.ResolveName(c.ProductBrandName)
}

func (c Config) EffectiveWorkerPollInterval() time.Duration {
	if c.WorkerPollInterval > 0 {
		return c.WorkerPollInterval
	}
	return 500 * time.Millisecond
}

func (c Config) EffectiveWorkerBatchSize() int {
	if c.WorkerBatchSize > 0 {
		return c.WorkerBatchSize
	}
	return 25
}

func (c Config) EffectivePrincipalCacheTTL() time.Duration {
	if c.PrincipalCacheTTL > 0 {
		return c.PrincipalCacheTTL
	}
	return identityprincipal.DefaultMaxCacheTTL
}

func databaseMigrationModeEnv(environment string) string {
	if value := strings.ToLower(strings.TrimSpace(os.Getenv("DATABASE_MIGRATION_MODE"))); value != "" {
		return value
	}
	switch strings.ToLower(strings.TrimSpace(environment)) {
	case "production":
		return "verify"
	default:
		return "apply"
	}
}

func (c Config) EffectiveDatabaseMigrationMode() string {
	if value := strings.ToLower(strings.TrimSpace(c.DatabaseMigrationMode)); value != "" {
		return value
	}
	if c.IsProduction() {
		return "verify"
	}
	return "apply"
}

func (c Config) ValidateSecurity() error {
	environment := strings.ToLower(strings.TrimSpace(c.Environment))
	if environment == "" {
		environment = "development"
	}
	if environment != "development" && environment != "production" {
		return fmt.Errorf("APP_ENV must be development or production")
	}
	if c.RuntimeTenantProvisionClientID != "" || c.RuntimeTenantProvisionSigningSecret != "" {
		if strings.TrimSpace(c.RuntimeTenantProvisionClientID) == "" || strings.ContainsAny(c.RuntimeTenantProvisionClientID, "\r\n") || len(c.RuntimeTenantProvisionSigningSecret) < 32 {
			return fmt.Errorf("RUNTIME_TENANT_PROVISION_CLIENT_ID and a signing secret of at least 32 bytes must be configured together")
		}
		if c.RuntimeTenantProvisionSigningSecret == c.IntegrationSecretKey || c.RuntimeTenantProvisionSigningSecret == c.AuditExportTokenKey {
			return fmt.Errorf("RUNTIME_TENANT_PROVISION_SIGNING_SECRET must be dedicated to tenant provisioning")
		}
	}
	if err := c.validateTenantProvisionFailurePoint(); err != nil {
		return err
	}
	if !c.IsProduction() {
		return nil
	}
	if c.RuntimeAllowDevIdentityHeaders {
		return fmt.Errorf("RUNTIME_ALLOW_DEV_IDENTITY_HEADERS must be false in production")
	}
	if strings.TrimSpace(c.AuditExportTokenKey) == "" || strings.TrimSpace(c.AuditExportTokenKey) == DevAuditExportTokenKey {
		return fmt.Errorf("AUDIT_EXPORT_TOKEN_KEY must be set to a non-default value in production")
	}
	if strings.TrimSpace(c.IntegrationSecretKey) == "" || strings.TrimSpace(c.IntegrationSecretKey) == DevIntegrationSecret || strings.TrimSpace(c.IntegrationSecretKey) == c.AuditExportTokenKey {
		return fmt.Errorf("INTEGRATION_SECRET_KEY must be set to a non-default value in production")
	}
	if strings.TrimSpace(c.IntegrationActiveKeyID) == "" {
		return fmt.Errorf("INTEGRATION_ACTIVE_KEY_ID must be set in production")
	}
	for _, origin := range c.CORSAllowedOrigins {
		if strings.TrimSpace(origin) == "*" {
			return fmt.Errorf("CORS_ALLOWED_ORIGINS must not contain * in production")
		}
	}
	if c.HTTPUnifiedListener {
		if err := c.validateProductionUnifiedListener(); err != nil {
			return err
		}
	} else {
		if err := c.validateProductionListenerOrigins(); err != nil {
			return err
		}
		if err := c.validateProductionListeners(); err != nil {
			return err
		}
	}
	if c.SchedulerEnabled && c.SchedulerPollInterval < time.Second {
		return fmt.Errorf("SCHEDULER_POLL_INTERVAL must be at least 1s in production")
	}
	if c.RecordTimerEnabled && c.RecordTimerPollInterval < time.Second {
		return fmt.Errorf("RECORD_TIMER_POLL_INTERVAL must be at least 1s in production")
	}
	if strings.TrimSpace(c.TelemetryEndpoint) != "" && c.TelemetryInsecure {
		return fmt.Errorf("TELEMETRY_INSECURE must be false in production")
	}
	return nil
}

func (c Config) validateTenantProvisionFailurePoint() error {
	point := strings.TrimSpace(c.TenantProvisionFailurePoint)
	if point == "" {
		return nil
	}
	environment := strings.ToLower(strings.TrimSpace(c.Environment))
	if environment != "development" {
		return fmt.Errorf("TENANT_PROVISION_FAILURE_POINT is allowed only when APP_ENV is development")
	}
	allowed := map[string]bool{
		"after_tenant": true, "after_identity_user": true,
		"after_identity_role": true, "after_role_assignment": true, "after_credential": true,
		"after_tenant_configuration": true, "after_receipt": true,
		"after_application_bootstrap": true,
	}
	if allowed[point] {
		return nil
	}
	if key := strings.TrimPrefix(point, "after_application_bootstrap_record:"); key != point && validTenantBootstrapFailureKey(key) {
		return nil
	}
	return fmt.Errorf("TENANT_PROVISION_FAILURE_POINT is invalid")
}

func validTenantBootstrapFailureKey(value string) bool {
	if value == "" || len(value) > 63 || value[0] < 'a' || value[0] > 'z' {
		return false
	}
	for _, current := range value[1:] {
		if !((current >= 'a' && current <= 'z') || (current >= '0' && current <= '9') || current == '_') {
			return false
		}
	}
	return true
}

func (c Config) validateProductionListeners() error {
	listeners := []struct {
		name string
		addr string
	}{
		{"HTTP_PUBLIC_ADDR", c.HTTPPublicAddr},
		{"HTTP_MANAGEMENT_ADDR", c.HTTPManagementAddr},
		{"HTTP_OPS_ADDR", c.HTTPOpsAddr},
	}
	seen := map[string]string{}
	for _, listener := range listeners {
		addr := strings.TrimSpace(listener.addr)
		if addr == "" {
			return fmt.Errorf("%s must be set in production", listener.name)
		}
		host, port, err := net.SplitHostPort(addr)
		if err != nil || strings.TrimSpace(port) == "" {
			return fmt.Errorf("%s must be a valid host:port listener address", listener.name)
		}
		key := strings.ToLower(net.JoinHostPort(strings.Trim(host, "[]"), port))
		if owner := seen[key]; owner != "" {
			return fmt.Errorf("%s must not share listener address %q with %s", listener.name, addr, owner)
		}
		seen[key] = listener.name
	}
	host, _, _ := net.SplitHostPort(strings.TrimSpace(c.HTTPOpsAddr))
	host = strings.Trim(host, "[]")
	private := false
	if ip := net.ParseIP(host); ip != nil {
		private = ip.IsLoopback() || ip.IsPrivate()
	}
	if !private {
		if !c.HTTPOpsAllowPublicBindBreakGlass || strings.TrimSpace(c.HTTPOpsPublicBindBreakGlassReason) == "" {
			return fmt.Errorf("HTTP_OPS_ADDR must bind a loopback/private IP in production unless reviewed break-glass is enabled with a reason")
		}
	}
	return nil
}

func (c Config) validateProductionUnifiedListener() error {
	if strings.TrimSpace(c.HTTPPublicAddr) != "" || strings.TrimSpace(c.HTTPManagementAddr) != "" || strings.TrimSpace(c.HTTPOpsAddr) != "" {
		return fmt.Errorf("HTTP_UNIFIED_LISTENER cannot be combined with HTTP_PUBLIC_ADDR, HTTP_MANAGEMENT_ADDR, or HTTP_OPS_ADDR")
	}
	if len(c.HTTPPublicOrigins) != 0 || len(c.HTTPManagementOrigins) != 0 || len(c.HTTPOpsOrigins) != 0 {
		return fmt.Errorf("HTTP_UNIFIED_LISTENER uses CORS_ALLOWED_ORIGINS and cannot be combined with listener-specific origins")
	}
	host := strings.TrimSpace(c.HTTPBindHost)
	port := strings.TrimPrefix(strings.TrimSpace(c.Port), ":")
	if host == "" || port == "" {
		return fmt.Errorf("HTTP_BIND_HOST and PORT must be set when HTTP_UNIFIED_LISTENER is enabled")
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil || portNumber < 1 || portNumber > 65535 {
		return fmt.Errorf("PORT must be a valid TCP port when HTTP_UNIFIED_LISTENER is enabled")
	}
	if len(c.CORSAllowedOrigins) == 0 {
		return fmt.Errorf("CORS_ALLOWED_ORIGINS must declare at least one exact HTTPS origin when HTTP_UNIFIED_LISTENER is enabled")
	}
	for _, raw := range c.CORSAllowedOrigins {
		origin := strings.TrimSpace(raw)
		parsed, err := url.Parse(origin)
		if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil ||
			parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
			return fmt.Errorf("CORS_ALLOWED_ORIGINS contains invalid production origin %q for HTTP_UNIFIED_LISTENER", raw)
		}
	}
	return nil
}

func (c Config) validateProductionListenerOrigins() error {
	groups := []struct {
		name    string
		origins []string
	}{
		{"HTTP_PUBLIC_ORIGINS", c.HTTPPublicOrigins},
		{"HTTP_MANAGEMENT_ORIGINS", c.HTTPManagementOrigins},
		{"HTTP_OPS_ORIGINS", c.HTTPOpsOrigins},
	}
	cors := map[string]bool{}
	for _, origin := range c.CORSAllowedOrigins {
		cors[strings.ToLower(strings.TrimSpace(origin))] = true
	}
	owners := map[string]string{}
	for _, group := range groups {
		if len(group.origins) == 0 {
			return fmt.Errorf("%s must declare at least one exact origin in production", group.name)
		}
		for _, raw := range group.origins {
			origin := strings.TrimSpace(raw)
			parsed, err := url.Parse(origin)
			if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil ||
				parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
				return fmt.Errorf("%s contains invalid production origin %q", group.name, raw)
			}
			key := strings.ToLower(origin)
			if owner := owners[key]; owner != "" && owner != group.name {
				return fmt.Errorf("Listener origin %q is shared by %s and %s", origin, owner, group.name)
			}
			owners[key] = group.name
			if !cors[key] {
				return fmt.Errorf("%s origin %q is missing from CORS_ALLOWED_ORIGINS", group.name, origin)
			}
		}
	}
	return nil
}

func (c Config) IsProduction() bool {
	return strings.EqualFold(strings.TrimSpace(c.Environment), "production")
}

func (c Config) HTTPAddr() string {
	port := strings.TrimSpace(c.Port)
	if port == "" {
		port = "8081"
	}
	port = strings.TrimPrefix(port, ":")
	host := strings.TrimSpace(c.HTTPBindHost)
	if host == "" {
		return ":" + port
	}
	return net.JoinHostPort(strings.Trim(host, "[]"), port)
}
