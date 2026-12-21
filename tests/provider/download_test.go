package provider_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/moutansos/pulumi-seaweedfs/tests/fixture"
)

// TestPluginDownload checks that the Pulumi CLI installs the plugin from a
// release by itself, as on a machine that has never seen it: a YAML program
// names the provider version and download URL, the Pulumi home starts empty,
// and nothing points at a local build.
//
// PLUGIN_VERSION selects the version. PLUGIN_DOWNLOAD_URL is the release host,
// such as github://api.github.com/moutansos/pulumi-seaweedfs; alternatively,
// PLUGIN_DIST_DIR serves the archives from `make dist` over local HTTP.
func TestPluginDownload(t *testing.T) {
	requireTools(t)
	version, url, dist := os.Getenv("PLUGIN_VERSION"), os.Getenv("PLUGIN_DOWNLOAD_URL"), os.Getenv("PLUGIN_DIST_DIR")
	if version == "" || (url == "") == (dist == "") {
		t.Skip("set PLUGIN_VERSION and one of PLUGIN_DOWNLOAD_URL or PLUGIN_DIST_DIR; run `make test-dist`")
	}
	if dist != "" {
		var mu sync.Mutex
		var requested []string
		files := http.FileServer(http.Dir(dist))
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			requested = append(requested, r.URL.Path)
			mu.Unlock()
			files.ServeHTTP(w, r)
		}))
		t.Cleanup(srv.Close)
		t.Cleanup(func() {
			mu.Lock()
			defer mu.Unlock()
			if len(requested) == 0 {
				t.Error("the CLI never requested the plugin archive")
			}
		})
		url = srv.URL
	}

	gw := fixture.Start(t, fixture.Options{})
	name := fixture.RandomName("dl-", 12)
	s := newStackWith(t, gw, map[string]string{"Pulumi.yaml": `name: plugin-download
runtime: yaml
resources:
  bucket:
    type: seaweedfs:index:Bucket
    properties: {name: ` + name + `}
    options:
      version: ` + version + `
      pluginDownloadURL: ` + url + `
outputs:
  arn: ${bucket.arn}
`}, true)
	s.up()
	if got := s.output("arn"); got != "arn:aws:s3:::"+name {
		t.Errorf("arn = %q", got)
	}
	if plugins := s.must("plugin", "ls"); !strings.Contains(plugins, "seaweedfs") || !strings.Contains(plugins, version) {
		t.Errorf("the plugin was not installed:\n%s", plugins)
	}
	s.must("preview", "--expect-no-changes")
	s.must("destroy", "--yes", "--skip-preview")
	if bucketExists(t, gw, name) {
		t.Fatal("destroy left the bucket")
	}
}
