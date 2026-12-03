package config

import (
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	t.Setenv("GEMCP_ENV", "")
	t.Setenv("GEMCP_ADDRESS", "")
	t.Setenv("GEMCP_DATABASE_URL", "")
	t.Setenv("GEMCP_DATABASE_CONNECT_TIMEOUT", "")
	t.Setenv("GEMCP_SHUTDOWN_TIMEOUT", "")
	t.Setenv("GEMCP_AUTO_MIGRATE", "")
	t.Setenv("GEMCP_SECURE_COOKIES", "")
	t.Setenv("GEMCP_PUBLIC_URL", "")
	t.Setenv("GEMCP_SCHEDULER_ENABLED", "")
	t.Setenv("GEMCP_LOCAL_PROCESS_ENABLED", "")
	t.Setenv("GEMCP_SSH_CLOUD_ENABLED", "")
	t.Setenv("GEMCP_DEV_SKIP_PASSWORD", "")
	t.Setenv("GEMCP_EDITION", "")
	t.Setenv("GEMCP_AUTODL_FLEX", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Address != ":8080" {
		t.Fatalf("Address = %q, want :8080", cfg.Address)
	}
	if cfg.DatabaseConnectTimeout != 10*time.Second {
		t.Fatalf("DatabaseConnectTimeout = %s", cfg.DatabaseConnectTimeout)
	}
	if !cfg.AutoMigrate {
		t.Fatal("development AutoMigrate defaulted to false")
	}
	if cfg.SelfHostedEnabled {
		t.Fatal("Self-hosted nodes defaulted to enabled")
	}
	if !cfg.SSHCloudEnabled || !cfg.LocalProcessEnabled || !cfg.SchedulerEnabled {
		t.Fatal("development local HTTP did not default Cloud SSH, local process, and scheduler on")
	}
	if cfg.PublicURL != "http://127.0.0.1:8080" {
		t.Fatalf("development PublicURL = %q", cfg.PublicURL)
	}
	if !cfg.SkipPassword {
		t.Fatal("development SkipPassword defaulted to false")
	}
	if cfg.Edition.String() != "full" || cfg.Edition.IsAutoDLTrain() {
		t.Fatalf("default edition = %q", cfg.Edition)
	}
}

func TestAutoDLTrainEditionDisablesOtherBackends(t *testing.T) {
	t.Setenv("GEMCP_ENV", "development")
	t.Setenv("GEMCP_EDITION", "autodl-train")
	t.Setenv("GEMCP_SSH_CLOUD_ENABLED", "true")
	t.Setenv("GEMCP_LOCAL_PROCESS_ENABLED", "true")
	t.Setenv("GEMCP_SELF_HOSTED_ENABLED", "true")
	t.Setenv("GEMCP_PUBLIC_URL", "")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Edition.IsAutoDLTrain() {
		t.Fatalf("edition = %q", cfg.Edition)
	}
	if cfg.SSHCloudEnabled || cfg.LocalProcessEnabled || cfg.SelfHostedEnabled {
		t.Fatalf("autodl-train left another backend enabled: %+v", cfg)
	}
	if !cfg.SchedulerEnabled {
		t.Fatal("autodl-train cleared the development scheduler default")
	}

	t.Setenv("GEMCP_EDITION", "lite")
	if _, err := Load(); err == nil {
		t.Fatal("Load() accepted an unknown GEMCP_EDITION")
	}
}

func TestAutoDLFlexRequiresTheTrainingEdition(t *testing.T) {
	t.Setenv("GEMCP_ENV", "production")
	t.Setenv("GEMCP_EDITION", "full")
	t.Setenv("GEMCP_AUTODL_FLEX", "true")
	if _, err := Load(); err == nil {
		t.Fatal("Load() accepted flex mode on the full edition")
	}
	t.Setenv("GEMCP_EDITION", "autodl-train")
	t.Setenv("GEMCP_SSH_CLOUD_ENABLED", "true")
	t.Setenv("GEMCP_LOCAL_PROCESS_ENABLED", "true")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.AutoDLFlex || cfg.SSHCloudEnabled || cfg.LocalProcessEnabled {
		t.Fatalf("flex config = %+v", cfg)
	}
}

func TestLocalProcessRequiresSSHCloud(t *testing.T) {
	t.Setenv("GEMCP_LOCAL_PROCESS_ENABLED", "true")
	t.Setenv("GEMCP_SSH_CLOUD_ENABLED", "false")
	if _, err := Load(); err == nil {
		t.Fatal("Load() accepted local process without Cloud SSH")
	}
	t.Setenv("GEMCP_SSH_CLOUD_ENABLED", "true")
	cfg, err := Load()
	if err != nil || !cfg.LocalProcessEnabled || !cfg.SSHCloudEnabled {
		t.Fatalf("local process config=%+v err=%v", cfg, err)
	}
}

func TestLoadProductionDefaultsDisableAutoMigrate(t *testing.T) {
	t.Setenv("GEMCP_ENV", "production")
	t.Setenv("GEMCP_AUTO_MIGRATE", "")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AutoMigrate {
		t.Fatal("production AutoMigrate defaulted to true")
	}
	if cfg.SkipPassword {
		t.Fatal("production SkipPassword defaulted to true")
	}
}

func TestProductionIgnoresDevSkipPassword(t *testing.T) {
	t.Setenv("GEMCP_ENV", "production")
	t.Setenv("GEMCP_DEV_SKIP_PASSWORD", "true")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SkipPassword {
		t.Fatal("production honored GEMCP_DEV_SKIP_PASSWORD")
	}
}

func TestLoadRejectsExamplePlaceholders(t *testing.T) {
	t.Setenv("GEMCP_MASTER_KEY", "generate-with-gemcp-keygen")
	if _, err := Load(); err == nil {
		t.Fatal("Load() accepted the example master key placeholder")
	}
	t.Setenv("GEMCP_MASTER_KEY", "")
	t.Setenv("GEMCP_BOOTSTRAP_TOKEN", "generate-with-gemcp-bootstrap-token")
	if _, err := Load(); err == nil {
		t.Fatal("Load() accepted the example bootstrap token placeholder")
	}
}

func TestLoadRejectsShortBootstrapToken(t *testing.T) {
	t.Setenv("GEMCP_BOOTSTRAP_TOKEN", "too-short")
	if _, err := Load(); err == nil {
		t.Fatal("Load() accepted short bootstrap token")
	}
}

func TestLoadRejectsInvalidBoolean(t *testing.T) {
	t.Setenv("GEMCP_AUTO_MIGRATE", "sometimes")
	if _, err := Load(); err == nil {
		t.Fatal("Load() accepted invalid boolean")
	}
}

func TestSelfHostedNodesAreOptInAndRequireHTTPSPublicOrigin(t *testing.T) {
	t.Setenv("GEMCP_ENV", "production")
	t.Setenv("GEMCP_SELF_HOSTED_ENABLED", "true")
	t.Setenv("GEMCP_PUBLIC_URL", "")
	if _, err := Load(); err == nil {
		t.Fatal("Load() accepted Self-hosted nodes without a public HTTPS origin")
	}
	t.Setenv("GEMCP_ENV", "development")
	t.Setenv("GEMCP_PUBLIC_URL", "http://gemcp.example.com")
	if _, err := Load(); err == nil {
		t.Fatal("Load() accepted Self-hosted nodes with a public HTTP origin")
	}
	t.Setenv("GEMCP_PUBLIC_URL", "http://127.0.0.1:18080")
	cfg, err := Load()
	if err != nil || !cfg.SelfHostedEnabled {
		t.Fatalf("loopback Self-hosted config=%+v err=%v", cfg, err)
	}
	t.Setenv("GEMCP_PUBLIC_URL", "https://gemcp.example.com")
	cfg, err = Load()
	if err != nil || !cfg.SelfHostedEnabled {
		t.Fatalf("Self-hosted config=%+v err=%v", cfg, err)
	}
}

func TestSchedulerIsOptInAndRequiresHTTPSPublicOrigin(t *testing.T) {
	t.Setenv("GEMCP_ENV", "production")
	t.Setenv("GEMCP_SCHEDULER_ENABLED", "")
	t.Setenv("GEMCP_PUBLIC_URL", "")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SchedulerEnabled {
		t.Fatal("production scheduler defaulted to enabled")
	}
	t.Setenv("GEMCP_ENV", "development")

	t.Setenv("GEMCP_SCHEDULER_ENABLED", "true")
	t.Setenv("GEMCP_PUBLIC_URL", "http://gemcp.example.com")
	if _, err := Load(); err == nil {
		t.Fatal("Load() accepted an HTTP Runner origin")
	}
	t.Setenv("GEMCP_PUBLIC_URL", "http://127.0.0.1:18080")
	cfg, err = Load()
	if err != nil || !cfg.SchedulerEnabled {
		t.Fatalf("loopback scheduler config = %+v, %v", cfg, err)
	}
	if HTTPSPublicOrigin(cfg.PublicURL) {
		t.Fatal("loopback HTTP origin was treated as an HTTPS callback origin")
	}
	t.Setenv("GEMCP_PUBLIC_URL", "https://gemcp.example.com")
	cfg, err = Load()
	if err != nil || !cfg.SchedulerEnabled || !HTTPSPublicOrigin(cfg.PublicURL) {
		t.Fatalf("enabled scheduler config = %+v, %v", cfg, err)
	}
}

func TestSSHCloudNodesAreOptIn(t *testing.T) {
	t.Setenv("GEMCP_ENV", "production")
	t.Setenv("GEMCP_LOCAL_PROCESS_ENABLED", "")
	t.Setenv("GEMCP_SSH_CLOUD_ENABLED", "")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SSHCloudEnabled {
		t.Fatal("production Cloud SSH nodes defaulted to enabled")
	}
	if cfg.LocalProcessEnabled {
		t.Fatal("production local process overlay defaulted to enabled")
	}
	t.Setenv("GEMCP_ENV", "development")
	t.Setenv("GEMCP_SSH_CLOUD_ENABLED", "true")
	cfg, err = Load()
	if err != nil || !cfg.SSHCloudEnabled {
		t.Fatalf("Cloud SSH config=%+v err=%v", cfg, err)
	}
}

func TestNonDevelopmentEnvironmentsStayOptIn(t *testing.T) {
	for _, environment := range []string{"staging", "prod", "Development"} {
		t.Setenv("GEMCP_ENV", environment)
		t.Setenv("GEMCP_AUTO_MIGRATE", "")
		t.Setenv("GEMCP_SSH_CLOUD_ENABLED", "")
		t.Setenv("GEMCP_LOCAL_PROCESS_ENABLED", "")
		t.Setenv("GEMCP_SCHEDULER_ENABLED", "")
		t.Setenv("GEMCP_DEV_SKIP_PASSWORD", "")
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.AutoMigrate || cfg.SSHCloudEnabled || cfg.LocalProcessEnabled || cfg.SchedulerEnabled || cfg.SkipPassword {
			t.Fatalf("%q must not default powerful capabilities on: %+v", environment, cfg)
		}
	}
}

func TestExecutionBoundsAreValidated(t *testing.T) {
	t.Setenv("GEMCP_GLOBAL_CONCURRENCY", "0")
	if _, err := Load(); err == nil {
		t.Fatal("Load() accepted zero global concurrency")
	}
	t.Setenv("GEMCP_GLOBAL_CONCURRENCY", "1")
	t.Setenv("GEMCP_RUNNER_SOURCE_MAX_BYTES", "1024")
	if _, err := Load(); err == nil {
		t.Fatal("Load() accepted a tiny source archive limit")
	}
}

func TestLoadRejectsInvalidDuration(t *testing.T) {
	t.Setenv("GEMCP_WATCHDOG_POLL_INTERVAL", "eventually")
	if _, err := Load(); err == nil {
		t.Fatal("Load() silently accepted an invalid duration")
	}
}

func TestLoadRejectsOverflowingIntegerDuration(t *testing.T) {
	t.Setenv("GEMCP_WATCHDOG_POLL_INTERVAL", "9223372036854775807")
	if _, err := Load(); err == nil {
		t.Fatal("Load() accepted an overflowing integer duration")
	}
}

func TestLoadDurations(t *testing.T) {
	t.Setenv("GEMCP_DATABASE_CONNECT_TIMEOUT", "3s")
	t.Setenv("GEMCP_SHUTDOWN_TIMEOUT", "20")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.DatabaseConnectTimeout != 3*time.Second {
		t.Fatalf("DatabaseConnectTimeout = %s", cfg.DatabaseConnectTimeout)
	}
	if cfg.ShutdownTimeout != 20*time.Second {
		t.Fatalf("ShutdownTimeout = %s", cfg.ShutdownTimeout)
	}
}
