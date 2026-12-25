package config

import (
	"fmt"
	"math"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const defaultDatabaseURL = "postgres://gemcp:gemcp@localhost:5432/gemcp?sslmode=disable"

// Loopback, because the development defaults skip the Owner password and run
// commands on this host. A container has to ask for a wider bind.
const defaultAddress = "127.0.0.1:8080"

type Config struct {
	Environment              string
	Address                  string
	DatabaseURL              string
	DatabaseConnectTimeout   time.Duration
	ShutdownTimeout          time.Duration
	LogLevel                 string
	MasterKey                string
	BootstrapToken           string
	AutoMigrate              bool
	SecureCookies            bool
	PublicURL                string
	SelfHostedEnabled        bool
	SSHCloudEnabled          bool
	LocalProcessEnabled      bool
	SkipPassword             bool
	SchedulerEnabled         bool
	GlobalConcurrency        int
	SchedulerPollInterval    time.Duration
	ExecutionLeaseDuration   time.Duration
	ProvisionTimeout         time.Duration
	ReconcileDelay           time.Duration
	CallbackGrace            time.Duration
	MaxAttempts              int
	RunnerSourceMaxBytes     int64
	WatchdogPollInterval     time.Duration
	WatchdogLeaseDuration    time.Duration
	WatchdogBatchSize        int
	NotificationPollInterval time.Duration
}

func Load() (Config, error) {
	environment := envOrDefault("GEMCP_ENV", "development")
	// Powerful capabilities default on only for the explicit development
	// environment (the GEMCP_ENV default). Anything else — production, staging,
	// or a typo like "prod" — stays opt-in, so a misspelled value can never
	// silently enable schema changes or host process execution.
	localDevelopment := environment == "development"
	// Local HTTP must migrate or /setup/status 500s while /healthz and /readyz
	// still return 200.
	autoMigrate, err := boolOrDefault("GEMCP_AUTO_MIGRATE", localDevelopment)
	if err != nil {
		return Config{}, err
	}
	secureCookies, err := boolOrDefault("GEMCP_SECURE_COOKIES", environment == "production")
	if err != nil {
		return Config{}, err
	}
	selfHostedEnabled, err := boolOrDefault("GEMCP_SELF_HOSTED_ENABLED", false)
	if err != nil {
		return Config{}, err
	}
	// Local HTTP (the implicit development default) must be able to register
	// loopback compute and schedule a CPU fixture without extra flags or
	// AutoDL secrets. Every other environment stays opt-in.
	sshCloudEnabled, err := boolOrDefault("GEMCP_SSH_CLOUD_ENABLED", localDevelopment)
	if err != nil {
		return Config{}, err
	}
	localProcessEnabled, err := boolOrDefault("GEMCP_LOCAL_PROCESS_ENABLED", localDevelopment)
	if err != nil {
		return Config{}, err
	}
	schedulerEnabled, err := boolOrDefault("GEMCP_SCHEDULER_ENABLED", localDevelopment)
	if err != nil {
		return Config{}, err
	}
	// Owner password is a local-dev nuisance switch only. Production and any
	// misspelled environment keep the check even if the flag is set.
	skipPassword := false
	if localDevelopment {
		skipPassword, err = boolOrDefault("GEMCP_DEV_SKIP_PASSWORD", true)
		if err != nil {
			return Config{}, err
		}
	}
	globalConcurrency, err := intOrDefault("GEMCP_GLOBAL_CONCURRENCY", 1)
	if err != nil {
		return Config{}, err
	}
	maxAttempts, err := intOrDefault("GEMCP_MAX_ATTEMPTS", 3)
	if err != nil {
		return Config{}, err
	}
	sourceMaxBytes, err := int64OrDefault("GEMCP_RUNNER_SOURCE_MAX_BYTES", 256<<20)
	if err != nil {
		return Config{}, err
	}
	watchdogBatchSize, err := intOrDefault("GEMCP_WATCHDOG_BATCH_SIZE", 100)
	if err != nil {
		return Config{}, err
	}
	databaseConnectTimeout, err := durationOrDefault("GEMCP_DATABASE_CONNECT_TIMEOUT", 10*time.Second)
	if err != nil {
		return Config{}, err
	}
	shutdownTimeout, err := durationOrDefault("GEMCP_SHUTDOWN_TIMEOUT", 15*time.Second)
	if err != nil {
		return Config{}, err
	}
	schedulerPollInterval, err := durationOrDefault("GEMCP_SCHEDULER_POLL_INTERVAL", 5*time.Second)
	if err != nil {
		return Config{}, err
	}
	executionLeaseDuration, err := durationOrDefault("GEMCP_EXECUTION_LEASE_DURATION", 2*time.Minute)
	if err != nil {
		return Config{}, err
	}
	provisionTimeout, err := durationOrDefault("GEMCP_PROVISION_TIMEOUT", 10*time.Minute)
	if err != nil {
		return Config{}, err
	}
	reconcileDelay, err := durationOrDefault("GEMCP_RECONCILE_DELAY", 2*time.Minute)
	if err != nil {
		return Config{}, err
	}
	callbackGrace, err := durationOrDefault("GEMCP_CALLBACK_GRACE", 45*time.Second)
	if err != nil {
		return Config{}, err
	}
	watchdogPollInterval, err := durationOrDefault("GEMCP_WATCHDOG_POLL_INTERVAL", 10*time.Second)
	if err != nil {
		return Config{}, err
	}
	watchdogLeaseDuration, err := durationOrDefault("GEMCP_WATCHDOG_LEASE_DURATION", 2*time.Minute)
	if err != nil {
		return Config{}, err
	}
	notificationPollInterval, err := durationOrDefault("GEMCP_NOTIFICATION_POLL_INTERVAL", 10*time.Second)
	if err != nil {
		return Config{}, err
	}
	cfg := Config{
		Environment:              environment,
		Address:                  envOrDefault("GEMCP_ADDRESS", defaultAddress),
		DatabaseURL:              envOrDefault("GEMCP_DATABASE_URL", defaultDatabaseURL),
		DatabaseConnectTimeout:   databaseConnectTimeout,
		ShutdownTimeout:          shutdownTimeout,
		LogLevel:                 strings.ToLower(envOrDefault("GEMCP_LOG_LEVEL", "info")),
		MasterKey:                strings.TrimSpace(os.Getenv("GEMCP_MASTER_KEY")),
		BootstrapToken:           strings.TrimSpace(os.Getenv("GEMCP_BOOTSTRAP_TOKEN")),
		AutoMigrate:              autoMigrate,
		SecureCookies:            secureCookies,
		PublicURL:                developmentPublicURL(environment, strings.TrimRight(strings.TrimSpace(os.Getenv("GEMCP_PUBLIC_URL")), "/")),
		SelfHostedEnabled:        selfHostedEnabled,
		SSHCloudEnabled:          sshCloudEnabled,
		LocalProcessEnabled:      localProcessEnabled,
		SkipPassword:             skipPassword,
		SchedulerEnabled:         schedulerEnabled,
		GlobalConcurrency:        globalConcurrency,
		SchedulerPollInterval:    schedulerPollInterval,
		ExecutionLeaseDuration:   executionLeaseDuration,
		ProvisionTimeout:         provisionTimeout,
		ReconcileDelay:           reconcileDelay,
		CallbackGrace:            callbackGrace,
		MaxAttempts:              maxAttempts,
		RunnerSourceMaxBytes:     sourceMaxBytes,
		WatchdogPollInterval:     watchdogPollInterval,
		WatchdogLeaseDuration:    watchdogLeaseDuration,
		WatchdogBatchSize:        watchdogBatchSize,
		NotificationPollInterval: notificationPollInterval,
	}

	if err := validateListenAddress(cfg); err != nil {
		return Config{}, err
	}
	if cfg.DatabaseURL == "" {
		return Config{}, fmt.Errorf("GEMCP_DATABASE_URL is required")
	}
	if isExamplePlaceholder(cfg.MasterKey, "generate-with-gemcp-keygen") {
		return Config{}, fmt.Errorf("GEMCP_MASTER_KEY is still the example placeholder; run ./scripts/bootstrap-local.sh or ./bin/gemcp keygen")
	}
	if isExamplePlaceholder(cfg.BootstrapToken, "generate-with-gemcp-bootstrap-token") {
		return Config{}, fmt.Errorf("GEMCP_BOOTSTRAP_TOKEN is still the example placeholder; run ./scripts/bootstrap-local.sh or ./bin/gemcp bootstrap-token")
	}
	if cfg.BootstrapToken != "" && len(cfg.BootstrapToken) < 32 {
		return Config{}, fmt.Errorf("GEMCP_BOOTSTRAP_TOKEN must contain at least 32 characters")
	}
	if cfg.DatabaseConnectTimeout <= 0 {
		return Config{}, fmt.Errorf("GEMCP_DATABASE_CONNECT_TIMEOUT must be positive")
	}
	if cfg.ShutdownTimeout <= 0 {
		return Config{}, fmt.Errorf("GEMCP_SHUTDOWN_TIMEOUT must be positive")
	}
	if cfg.GlobalConcurrency < 1 || cfg.GlobalConcurrency > 100 {
		return Config{}, fmt.Errorf("GEMCP_GLOBAL_CONCURRENCY must be between 1 and 100")
	}
	if cfg.MaxAttempts < 1 || cfg.MaxAttempts > 10 {
		return Config{}, fmt.Errorf("GEMCP_MAX_ATTEMPTS must be between 1 and 10")
	}
	if cfg.RunnerSourceMaxBytes < 1<<20 || cfg.RunnerSourceMaxBytes > 1<<30 {
		return Config{}, fmt.Errorf("GEMCP_RUNNER_SOURCE_MAX_BYTES must be between 1 MiB and 1 GiB")
	}
	if cfg.SchedulerPollInterval <= 0 || cfg.ExecutionLeaseDuration < 30*time.Second || cfg.ProvisionTimeout <= 0 || cfg.ProvisionTimeout > 24*time.Hour || cfg.ReconcileDelay <= 0 || cfg.CallbackGrace <= 0 {
		return Config{}, fmt.Errorf("scheduler timing configuration is invalid")
	}
	if cfg.WatchdogPollInterval <= 0 || cfg.WatchdogLeaseDuration < 30*time.Second || cfg.WatchdogBatchSize < 1 || cfg.WatchdogBatchSize > 1000 {
		return Config{}, fmt.Errorf("watchdog timing configuration is invalid")
	}
	if cfg.NotificationPollInterval <= 0 {
		return Config{}, fmt.Errorf("GEMCP_NOTIFICATION_POLL_INTERVAL must be positive")
	}
	if cfg.SchedulerEnabled {
		if !acceptablePublicOrigin(cfg.PublicURL, true) {
			return Config{}, fmt.Errorf("GEMCP_PUBLIC_URL must be a credential-free HTTPS origin, or loopback HTTP, when scheduling is enabled")
		}
	}
	if cfg.SelfHostedEnabled {
		if !acceptablePublicOrigin(cfg.PublicURL, true) {
			return Config{}, fmt.Errorf("GEMCP_PUBLIC_URL must be a credential-free HTTPS origin, or loopback HTTP, when Self-hosted nodes are enabled")
		}
	}
	if cfg.LocalProcessEnabled && !cfg.SSHCloudEnabled {
		return Config{}, fmt.Errorf("GEMCP_LOCAL_PROCESS_ENABLED requires GEMCP_SSH_CLOUD_ENABLED")
	}
	return cfg, nil
}

// validateListenAddress allows passwordless Owner login and local host
// execution only on a loopback address, because both trust every client that
// can connect. An empty or unspecified host means every interface. Hostnames
// other than localhost are not resolved, so they count as exposed.
func validateListenAddress(cfg Config) error {
	host, port, err := net.SplitHostPort(cfg.Address)
	if err != nil {
		return fmt.Errorf("GEMCP_ADDRESS must be host:port or :port")
	}
	if isLoopbackHost(host) {
		return nil
	}
	var turnOff []string
	if cfg.SkipPassword {
		turnOff = append(turnOff, "GEMCP_DEV_SKIP_PASSWORD=false")
	}
	if cfg.LocalProcessEnabled {
		turnOff = append(turnOff, "GEMCP_LOCAL_PROCESS_ENABLED=false")
	}
	if len(turnOff) == 0 {
		return nil
	}
	return fmt.Errorf("GEMCP_ADDRESS=%s is not loopback, so passwordless login and local host execution are refused; listen on %s or set %s",
		cfg.Address, net.JoinHostPort("127.0.0.1", port), strings.Join(turnOff, " and "))
}

func developmentPublicURL(environment, publicURL string) string {
	if publicURL != "" || environment == "production" {
		return publicURL
	}
	return "http://127.0.0.1:8080"
}

func HTTPSPublicOrigin(raw string) bool {
	return acceptablePublicOrigin(raw, false)
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func acceptablePublicOrigin(raw string, allowLoopbackHTTP bool) bool {
	parsed, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || strings.Trim(parsed.Path, "/") != "" {
		return false
	}
	switch parsed.Scheme {
	case "https":
		return true
	case "http":
		return allowLoopbackHTTP && isLoopbackHost(parsed.Hostname())
	default:
		return false
	}
}

func isExamplePlaceholder(value, placeholder string) bool {
	return strings.EqualFold(strings.TrimSpace(value), placeholder)
}

func envOrDefault(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func boolOrDefault(key string, fallback bool) (bool, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s must be true or false", key)
	}
	return value, nil
}

func intOrDefault(key string, fallback int) (int, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer", key)
	}
	return value, nil
}

func int64OrDefault(key string, fallback int64) (int64, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer", key)
	}
	return value, nil
}

func durationOrDefault(key string, fallback time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	if seconds, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if seconds > math.MaxInt64/int64(time.Second) || seconds < math.MinInt64/int64(time.Second) {
			return 0, fmt.Errorf("%s is outside the supported duration range", key)
		}
		return time.Duration(seconds) * time.Second, nil
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be a duration or integer seconds", key)
	}
	return parsed, nil
}
