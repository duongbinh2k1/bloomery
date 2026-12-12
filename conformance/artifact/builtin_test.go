package artifact

import (
	"net/http/httptest"
	"os"
	"testing"

	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"
	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/artifact"
	_ "github.com/duongbinh2k1/bloomery/plugins/builtin"
)

// fakeS3 serves an in-memory S3 API; S3_TEST_ENDPOINT (with
// AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY, e.g. a MinIO) replaces it.
func fakeS3(t *testing.T) plugin.Config {
	if ep := os.Getenv("S3_TEST_ENDPOINT"); ep != "" {
		return plugin.Config{"endpoint": ep, "bucket": "bloomery-conformance", "createBucket": true, "pathStyle": true, "prefix": "t/"}
	}
	srv := httptest.NewServer(gofakes3.New(s3mem.New()).Server())
	t.Cleanup(srv.Close)
	t.Setenv("CONFORMANCE_S3_KEY", "test")
	t.Setenv("CONFORMANCE_S3_SECRET", "test-secret")
	return plugin.Config{"endpoint": srv.URL, "bucket": "bloomery", "createBucket": true, "pathStyle": true,
		"region": "us-east-1", "prefix": "artifacts", "accessKeyEnv": "CONFORMANCE_S3_KEY", "secretKeyEnv": "CONFORMANCE_S3_SECRET"}
}

func TestBuiltinStores(t *testing.T) {
	cfgs := map[string]func(t *testing.T) plugin.Config{
		"fs": func(t *testing.T) plugin.Config { return plugin.Config{"dir": t.TempDir()} },
		"s3": fakeS3,
	}
	for _, name := range artifact.Builtins.Names() {
		t.Run(name, func(t *testing.T) {
			cfg, ok := cfgs[name]
			require.True(t, ok, "add a conformance config for builtin store %q", name)
			s, err := artifact.Builtins.New(t.Context(), name, cfg(t), plugin.Host{})
			require.NoError(t, err)
			Run(t, s)
		})
	}
}
