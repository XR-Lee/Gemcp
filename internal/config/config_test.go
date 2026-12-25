package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestMain drops GEMCP_ variables inherited from the shell, such as a sourced
// .env, so every test sees only the values it sets.
func TestMain(m *testing.M) {
	for _, entry := range os.Environ() {
		if key, _, _ := strings.Cut(entry, "="); strings.HasPrefix(key, "GEMCP_") {
			os.Unsetenv(key)
		}
	}
	os.Exit(m.Run())
}

// Host forms net.Listen accepts. An empty or unspecified host listens on every
// interface, and Load does not resolve hostnames.
var (
	loopbackAddresses = []string{
		"127.0.0.1:18080", "127.8.9.10:18080", "localhost:18080", "LocalHost:18080",
		"[::1]:18080", "[::ffff:127.0.0.1]:18080",
	}
	exposedAddresses = []string{
		":18080", "0.0.0.0:18080", "[::]:18080", "[::ffff:0.0.0.0]:18080",
		"192.168.1.20:18080", "10.0.0.5:18080", "172.17.0.1:18080", "[fd00::5]:18080", "[fe80::1%eth0]:18080",
		"203.0.113.7:18080", "[2001:db8::7]:18080",
		"gemcp.local:18080", "localhost.example.com:18080", "127.0.0.1.example.com:18080",
	}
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

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Address != "127.0.0.1:8080" {
		t.Fatalf("Address = %q, want 127.0.0.1:8080", cfg.Address)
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
}

// setListenEnv sets everything the listen address check depends on. An empty
// value means the variable is unset.
func setListenEnv(t *testing.T, environment, address, skipPassword, localProcess string) {
	t.Helper()
	t.Setenv("GEMCP_ENV", environment)
	t.Setenv("GEMCP_ADDRESS", address)
	t.Setenv("GEMCP_DEV_SKIP_PASSWORD", skipPassword)
	t.Setenv("GEMCP_LOCAL_PROCESS_ENABLED", localProcess)
	t.Setenv("GEMCP_SSH_CLOUD_ENABLED", "true")
	t.Setenv("GEMCP_SCHEDULER_ENABLED", "")
	t.Setenv("GEMCP_PUBLIC_URL", "")
}

func TestLoopbackBindKeepsLocalDevelopment(t *testing.T) {
	for _, address := range loopbackAddresses {
		for name, flag := range map[string]string{"defaults": "", "explicit": "true"} {
			t.Run(address+" "+name, func(t *testing.T) {
				setListenEnv(t, "development", address, flag, flag)
				cfg, err := Load()
				if err != nil {
					t.Fatalf("Load() refused a loopback bind: %v", err)
				}
				if cfg.Address != address || !cfg.SkipPassword || !cfg.LocalProcessEnabled || !cfg.SchedulerEnabled {
					t.Fatalf("loopback development config = %+v", cfg)
				}
			})
		}
	}
}

func TestExposedBindRefusesPasswordlessLoginAndLocalExecution(t *testing.T) {
	for _, test := range []struct {
		name, environment, skipPassword, localProcess string
		// Settings the error must tell the operator to turn off.
		namesSkipPassword, namesLocalProcess bool
	}{
		{"unset environment", "", "", "", true, true},
		{"development defaults", "development", "", "", true, true},
		{"development explicit", "development", "true", "true", true, true},
		{"passwordless login only", "development", "true", "false", true, false},
		{"passwordless login by default", "development", "", "false", true, false},
		{"local execution only", "development", "false", "true", false, true},
		{"local execution by default", "development", "false", "", false, true},
		{"staging local execution", "staging", "", "true", false, true},
		{"production local execution", "production", "", "true", false, true},
	} {
		for _, address := range exposedAddresses {
			t.Run(test.name+" "+address, func(t *testing.T) {
				setListenEnv(t, test.environment, address, test.skipPassword, test.localProcess)
				_, err := Load()
				if err == nil {
					t.Fatal("Load() accepted passwordless login or local execution on an exposed bind")
				}
				message := err.Error()
				if !strings.Contains(message, "GEMCP_ADDRESS="+address+" ") || !strings.Contains(message, "listen on 127.0.0.1:18080 ") {
					t.Fatalf("error does not name the address and its loopback replacement: %v", err)
				}
				if strings.Contains(message, "GEMCP_DEV_SKIP_PASSWORD=false") != test.namesSkipPassword ||
					strings.Contains(message, "GEMCP_LOCAL_PROCESS_ENABLED=false") != test.namesLocalProcess {
					t.Fatalf("error names the wrong settings: %v", err)
				}
			})
		}
	}
}

func TestExposedBindLoadsWithoutThem(t *testing.T) {
	for _, test := range []struct{ name, environment, skipPassword, localProcess string }{
		{"development with both off", "development", "false", "false"},
		{"production defaults", "production", "", ""},
		{"production ignores the development switch", "production", "true", ""},
	} {
		for _, address := range exposedAddresses {
			t.Run(test.name+" "+address, func(t *testing.T) {
				setListenEnv(t, test.environment, address, test.skipPassword, test.localProcess)
				cfg, err := Load()
				if err != nil {
					t.Fatalf("Load() error = %v", err)
				}
				if cfg.Address != address || cfg.SkipPassword || cfg.LocalProcessEnabled || !cfg.SSHCloudEnabled {
					t.Fatalf("exposed config = %+v", cfg)
				}
			})
		}
	}
}

func TestLocalExecutionOutsideDevelopmentNeedsLoopback(t *testing.T) {
	setListenEnv(t, "production", "", "", "true")
	cfg, err := Load()
	if err != nil || cfg.Address != "127.0.0.1:8080" || !cfg.LocalProcessEnabled || cfg.SkipPassword {
		t.Fatalf("loopback production config=%+v err=%v", cfg, err)
	}
	t.Setenv("GEMCP_ADDRESS", ":8080")
	if _, err := Load(); err == nil {
		t.Fatal("Load() accepted production local execution on every interface")
	}
}

func TestLoadRejectsMalformedAddress(t *testing.T) {
	for _, address := range []string{"8080", "127.0.0.1", "localhost", "::1", "[::1]", "http://127.0.0.1:8080"} {
		setListenEnv(t, "development", address, "false", "false")
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "must be host:port or :port") {
			t.Fatalf("GEMCP_ADDRESS=%s: error = %v", address, err)
		}
	}
}

// loadTemplate loads a shipped environment file.
func loadTemplate(t *testing.T, path ...string) Config {
	t.Helper()
	payload, err := os.ReadFile(filepath.Join(path...))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(payload), "\n") {
		key, value, skip, err := parseDotEnvLine(line)
		if err != nil {
			t.Fatal(err)
		}
		if !skip {
			t.Setenv(key, value)
		}
	}
	// The templates ship placeholders that Load rejects by design.
	t.Setenv("GEMCP_MASTER_KEY", "")
	t.Setenv("GEMCP_BOOTSTRAP_TOKEN", "")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() refused %s: %v", filepath.Join(path...), err)
	}
	return cfg
}

func TestLocalTemplateListensOnLoopback(t *testing.T) {
	cfg := loadTemplate(t, "..", "..", "deploy", "env.local.example")
	if cfg.Address != "127.0.0.1:8080" || !cfg.SkipPassword || !cfg.LocalProcessEnabled || !cfg.SchedulerEnabled {
		t.Fatalf("local template config = %+v", cfg)
	}
}

// The loopback default would leave a container healthy but unreachable through
// its published port, so the image and Compose must ask for every interface.
func TestProductionContainerListensOnEveryInterface(t *testing.T) {
	cfg := loadTemplate(t, "..", "..", ".env.example")
	if cfg.Environment != "production" || cfg.Address != ":8080" || cfg.SkipPassword || cfg.LocalProcessEnabled {
		t.Fatalf("production template config = %+v", cfg)
	}
	for path, want := range map[string]string{
		filepath.Join("..", "..", "Dockerfile"):                   "\nENV GEMCP_ADDRESS=:8080\n",
		filepath.Join("..", "..", "deploy", "docker-compose.yml"): `GEMCP_ADDRESS: "${GEMCP_ADDRESS:-:8080}"`,
	} {
		payload, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(payload), want) {
			t.Fatalf("%s does not contain %q", path, want)
		}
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
