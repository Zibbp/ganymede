package tests

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	osExec "os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gavv/httpexpect/v2"
	"github.com/joho/godotenv"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/assert"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/zibbp/ganymede/internal/config"
	"github.com/zibbp/ganymede/internal/server"
	tasks_worker "github.com/zibbp/ganymede/internal/tasks/worker"
	"github.com/zibbp/ganymede/internal/worker"
)

var (
	TestPostgresDatabase = "ganymede"
	TestPostgresUser     = "ganymede"
	TestPostgresPassword = "ganymede"
)

// testChatRenderArgs is faster for tests. Set TESTS_FULL_CHAT_RENDER=true to use production defaults.
const testChatRenderArgs = "-h 1440 -w 340 --framerate 5 --font Inter --font-size 13 --bttv=false --ffz=false --stv=false"

// setupPostgresTestContainer sets up a postgres container for testing
func setupPostgresTestContainer(ctx context.Context) (*postgres.PostgresContainer, error) {
	pgContainer, err := postgres.Run(ctx, "postgres:17-alpine",
		postgres.WithDatabase(TestPostgresDatabase),
		postgres.WithUsername(TestPostgresUser),
		postgres.WithPassword(TestPostgresPassword),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).
				WithStartupTimeout(5*time.Second)),
	)

	if err != nil {
		return nil, err
	}

	return pgContainer, nil
}

// getRootPath returns the root path of the project
// Git is the simplest way to get the root path of the project
func getRootPath(t *testing.T) string {
	e := osExec.Command("git", "rev-parse", "--show-toplevel")
	out, err := e.Output()
	if err != nil {
		t.Logf("Could not get root path: %v", err)
	}
	return strings.Trim(string(out), "\n")
}
func setupEnvironment(t *testing.T, postgresHost string, postgresPort string) {
	// Load .env file if available (for local development)
	envPath := filepath.Join(getRootPath(t), ".env")
	_ = godotenv.Load(envPath)

	t.Log(envPath)

	// Set the environment variables specific to the test
	assert.NoError(t, os.Setenv("TESTS_LOGGING", "true")) // Disable logging for tests
	assert.NoError(t, os.Setenv("DEBUG", "true"))
	// Tests trigger periodic jobs explicitly when needed.
	assert.NoError(t, os.Setenv("TESTS_DISABLE_PERIODIC_JOBS", "true"))
	assert.NoError(t, os.Setenv("DB_HOST", postgresHost))
	assert.NoError(t, os.Setenv("DB_PORT", postgresPort))
	assert.NoError(t, os.Setenv("DB_NAME", TestPostgresDatabase))
	assert.NoError(t, os.Setenv("DB_USER", TestPostgresUser))
	assert.NoError(t, os.Setenv("DB_PASS", TestPostgresPassword))

	testsTmpDir := os.Getenv("TESTS_TMP_DIR")
	if testsTmpDir == "" {
		testsTmpDir = "/tmp"
	}
	if info, err := os.Stat(testsTmpDir); err != nil || !info.IsDir() {
		testsTmpDir = os.TempDir()
	}

	// Set paths
	// set temporary directories
	videosDir, err := os.MkdirTemp(testsTmpDir, "ganymede-tests")
	assert.NoError(t, err)
	assert.NoError(t, os.Setenv("VIDEOS_DIR", videosDir))
	t.Log("VIDEOS_DIR", videosDir)

	tempDir, err := os.MkdirTemp(testsTmpDir, "ganymede-tests")
	assert.NoError(t, err)
	assert.NoError(t, os.Setenv("TEMP_DIR", tempDir))
	t.Log("TEMP_DIR", tempDir)

	configDir, err := os.MkdirTemp(testsTmpDir, "ganymede-tests")
	assert.NoError(t, err)
	assert.NoError(t, os.Setenv("CONFIG_DIR", configDir))
	t.Log("CONFIG_DIR", configDir)

	// Disable the storage check: test hosts may have little free space.
	// Tests that need it opt back in.
	assert.NoError(t, os.WriteFile(filepath.Join(configDir, "config.json"), []byte(`{"registration_enabled":true,"archive":{"storage_check_enabled":false}}`), 0o600))

	logsDir, err := os.MkdirTemp(testsTmpDir, "ganymede-tests")
	assert.NoError(t, err)
	assert.NoError(t, os.Setenv("LOGS_DIR", logsDir))
	t.Log("LOGS_DIR", logsDir)
}

// Setup initializes the integration test environment.
// It setups up the entire application and returns the various services for testing.
// A Postgres Testcontainer is used to provide a real database for further tersting.
// Used for service tests in internal/<service>/<service>_test.go
func Setup(t *testing.T) (*server.Application, error) {
	return setup(t, true)
}

// SetupWithoutWorker initializes the integration test application and
// database without starting an in-process River worker. Tests that need to
// simulate an ungraceful worker crash can start a disposable worker
// subprocess with StartCrashableWorker.
func SetupWithoutWorker(t *testing.T) (*server.Application, error) {
	return setup(t, false)
}

func setup(t *testing.T, startWorker bool) (*server.Application, error) {
	// Skip tests that require secret environment variables (e.g. if running in CI against a fork)
	if os.Getenv("SKIP_SECRET_TESTS") == "true" {
		t.Skip("Skipping test that requires secret environment variables")
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	postgresContainer, err := setupPostgresTestContainer(ctx)
	if err != nil {
		t.Fatalf("Could not start postgres container: %v", err)
	}

	// Register cleanup
	t.Cleanup(func() {
		Cleanup(t)
		if postgresContainer != nil {
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cleanupCancel()
			_ = postgresContainer.Terminate(cleanupCtx)
		}
	})

	postgresPort, err := postgresContainer.MappedPort(ctx, "5432")
	assert.NoError(t, err)

	postgresIp, err := postgresContainer.Host(ctx)
	assert.NoError(t, err)

	t.Log("Postgres IP:", postgresIp)

	// Setup env vars
	setupEnvironment(t, postgresIp, postgresPort.Port())

	// Create the application. This does not start the HTTP server
	app, err := server.SetupApplication(ctx)
	if err != nil {
		return nil, err
	}

	// Set config to defaults
	cfg := config.Get()
	cfg.SetDefaults()
	// Tests explicitly exercise registration.
	cfg.RegistrationEnabled = true
	if os.Getenv("TESTS_FULL_CHAT_RENDER") != "true" {
		cfg.Parameters.ChatRender = testChatRenderArgs
	}
	// Low-space behavior is tested explicitly.
	cfg.Archive.StorageCheckEnabled = false
	assert.NoError(t, config.UpdateConfig(cfg))

	var workerClient *tasks_worker.RiverWorkerClient
	if startWorker {
		workerClient, err = worker.SetupWorker(ctx)
		if err != nil {
			return nil, err
		}

		if err := workerClient.Start(); err != nil {
			return nil, err
		}
	}
	t.Cleanup(func() {
		cancel()
		if workerClient != nil {
			shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer shutdownCancel()
			if err := workerClient.Stop(shutdownCtx); err != nil {
				log.Error().Err(err).Msg("error stopping test River worker")
			}
			if err := workerClient.Close(); err != nil {
				log.Error().Err(err).Msg("error closing test River worker")
			}
		}
		if err := app.Database.Close(); err != nil {
			log.Error().Err(err).Msg("error closing test application database")
		}
	})

	return app, nil

}

// SetupHTTP is similar to Setup but starts the HTTP server for testing end-to-end http requests.
// Used for tests in internal/transport/http
func SetupHTTP(t *testing.T) (*httpexpect.Expect, error) {
	// Skip tests that require secret environment variables (e.g. if running in CI against a fork)
	if os.Getenv("SKIP_SECRET_TESTS") == "true" {
		t.Skip("Skipping test that requires secret environment variables")
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	postgresContainer, err := setupPostgresTestContainer(ctx)
	if err != nil {
		t.Fatalf("Could not start postgres container: %v", err)
	}

	// Register cleanup
	t.Cleanup(func() {
		Cleanup(t)
		if postgresContainer != nil {
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cleanupCancel()
			_ = postgresContainer.Terminate(cleanupCtx)
		}
	})

	postgresPort, err := postgresContainer.MappedPort(ctx, "5432")
	assert.NoError(t, err)

	postgresIp, err := postgresContainer.Host(ctx)
	assert.NoError(t, err)

	t.Log("Postgres IP:", postgresIp)

	// Setup env vars
	setupEnvironment(t, postgresIp, postgresPort.Port())

	// Get free port for Ganymede to run on
	port, err := getFreePort()
	assert.NoError(t, err)
	assert.NoError(t, os.Setenv("APP_PORT", fmt.Sprintf("%d", port)))

	// Start the application
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		err = server.Run(ctx)
		assert.NoError(t, err)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-serverDone:
		case <-time.After(15 * time.Second):
			log.Error().Msg("timed out waiting for test server shutdown")
		}
	})

	// Wait for the application to start
	waitForHTTPReady(t, port, 30*time.Second)

	e := httpexpect.WithConfig(httpexpect.Config{
		BaseURL:  fmt.Sprintf("http://localhost:%d/api/v1", port),
		Reporter: httpexpect.NewAssertReporter(t),
		Client: &http.Client{
			Jar: httpexpect.NewCookieJar(),
		},
	})

	// // Start worker
	// workerClient, err := worker.SetupWorker(ctx)
	// if err != nil {
	// 	return nil, err
	// }

	// go func() {
	// 	if err := workerClient.Start(); err != nil {
	// 		log.Panic().Err(err).Msg("Error running river worker")
	// 	}
	// }()

	return e, nil
}

// Cleanup cleans up the test environment
func Cleanup(t *testing.T) {
	// Cleanup temporary directories
	assert.NoError(t, os.RemoveAll(os.Getenv("VIDEOS_DIR")))
	assert.NoError(t, os.RemoveAll(os.Getenv("TEMP_DIR")))
	assert.NoError(t, os.RemoveAll(os.Getenv("CONFIG_DIR")))
	assert.NoError(t, os.RemoveAll(os.Getenv("LOGS_DIR")))
}

// waitForHTTPReady polls /health until the test server is ready.
func waitForHTTPReady(t *testing.T, port int, timeout time.Duration) {
	t.Helper()

	client := &http.Client{Timeout: time.Second}
	url := fmt.Sprintf("http://127.0.0.1:%d/health", port)
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		resp, err := client.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
			lastErr = fmt.Errorf("health endpoint returned %s", resp.Status)
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for test HTTP server: %v", lastErr)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// getFreePort returns a free port on the host
func getFreePort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer func() {
		_ = listener.Close()
	}()

	addr := listener.Addr().(*net.TCPAddr)
	return addr.Port, nil
}
