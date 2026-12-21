package fixture

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	Main(m)
}

func TestImagesArePinnedByDigest(t *testing.T) {
	images := Images()
	if len(images) < 2 {
		t.Fatalf("want at least two pinned releases, got %d", len(images))
	}
	for _, img := range images {
		if !strings.Contains(img.Ref, "@sha256:") {
			t.Errorf("%s is not pinned by digest", img.Ref)
		}
		if got := ReleaseOf(img.Ref); got != img.Release {
			t.Errorf("release %q has image tag %q", img.Release, got)
		}
	}
	if DefaultImage() != images[0].Ref {
		t.Errorf("default image is not the first entry")
	}
}

func TestReleaseOf(t *testing.T) {
	for ref, want := range map[string]string{
		"chrislusf/seaweedfs:4.58@sha256:abc": "4.58",
		"chrislusf/seaweedfs:4.58":            "4.58",
		"localhost:5000/seaweedfs@sha256:abc": "",
		"localhost:5000/seaweedfs":            "",
		"chrislusf/seaweedfs":                 "",
	} {
		if got := ReleaseOf(ref); got != want {
			t.Errorf("ReleaseOf(%q) = %q, want %q", ref, got, want)
		}
	}
}

func TestStaticConfigArchive(t *testing.T) {
	data, err := staticConfigArchive("AKIAEXAMPLE", "secret-value")
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(bytes.NewReader(data))
	hdr, err := tr.Next()
	if err != nil {
		t.Fatal(err)
	}
	if hdr.Name != "s3.json" {
		t.Errorf("entry name %q", hdr.Name)
	}
	body, err := io.ReadAll(tr)
	if err != nil {
		t.Fatal(err)
	}
	var cfg staticConfig
	if err := json.Unmarshal(body, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Identities) != 1 || cfg.Identities[0].Name != AdminUser ||
		cfg.Identities[0].Credentials[0].SecretKey != "secret-value" {
		t.Errorf("unexpected config %+v", cfg)
	}
	if _, err := tr.Next(); err != io.EOF {
		t.Errorf("want exactly one entry, next: %v", err)
	}
}

func TestRestrictedHTTPClientBlocksEgress(t *testing.T) {
	c := RestrictedHTTPClient("http://127.0.0.1:1")
	for _, target := range []string{"http://169.254.169.254/latest/meta-data/", "https://sts.amazonaws.com/", "http://127.0.0.1:2/"} {
		_, err := c.Get(target)
		if !errors.Is(err, ErrEgressBlocked) {
			t.Errorf("GET %s: want ErrEgressBlocked, got %v", target, err)
		}
	}
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	if _, err := c.Get("https://example.com/"); !errors.Is(err, ErrEgressBlocked) {
		t.Errorf("proxy environment changed routing: %v", err)
	}
}

func TestRandomValues(t *testing.T) {
	id, err := RandomAccessKeyID()
	if err != nil || len(id) != 20 || !strings.HasPrefix(id, "AKIA") {
		t.Errorf("RandomAccessKeyID = %q, %v", id, err)
	}
	a, _ := RandomSecret(40)
	b, _ := RandomSecret(40)
	if len(a) != 40 || a == b {
		t.Errorf("RandomSecret produced %q and %q", a, b)
	}
}

func TestVersionFromTag(t *testing.T) {
	for tag, want := range map[string]string{
		"4.58": "4.58", "4.58_large_disk": "4.58", "4.58_large_disk_full": "4.58",
		"latest": "", "dev": "", "": "", "3.97": "3.97",
	} {
		if got := versionFromTag(tag); got != want {
			t.Errorf("versionFromTag(%q) = %q, want %q", tag, got, want)
		}
	}
}

func TestSweepTargetsSparesKeptOnNormalExit(t *testing.T) {
	ps := "aaa pulumi-sw-kept\nbbb pulumi-sw-other\n"
	kept := map[string]struct{}{"pulumi-sw-kept": {}}
	if got := sweepTargets(ps, kept, false); len(got) != 1 || got[0] != "bbb" {
		t.Errorf("normal exit: got %v, want [bbb]", got)
	}
	if got := sweepTargets(ps, kept, true); len(got) != 2 {
		t.Errorf("abort: got %v, want both", got)
	}
	if got := sweepTargets("", kept, true); len(got) != 0 {
		t.Errorf("empty output: got %v", got)
	}
}
