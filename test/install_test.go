package integration

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestInstallerVerifiesChecksumAndInstallsInPathWithSpaces(t *testing.T) {
	for _, bad := range []bool{false, true} {
		t.Run(fmt.Sprint(bad), func(t *testing.T) {
			var archive bytes.Buffer
			gz := gzip.NewWriter(&archive)
			tw := tar.NewWriter(gz)
			body := []byte("#!/bin/sh\necho 'al version test'\n")
			tw.WriteHeader(&tar.Header{Name: "al", Mode: 0755, Size: int64(len(body))})
			tw.Write(body)
			tw.Close()
			gz.Close()
			sum := sha256.Sum256(archive.Bytes())
			name := fmt.Sprintf("agent-library-cli_0.1.0_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
			digest := hex.EncodeToString(sum[:])
			if bad {
				digest = strings.Repeat("0", 64)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch filepath.Base(r.URL.Path) {
				case name:
					w.Write(archive.Bytes())
				case "checksums.txt":
					fmt.Fprintf(w, "%s  %s\n", digest, name)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			dir := filepath.Join(t.TempDir(), "bin with spaces")
			cmd := exec.Command("sh", "../scripts/install.sh")
			cmd.Env = append(os.Environ(), "AL_VERSION=0.1.0", "AL_DOWNLOAD_BASE="+server.URL, "AL_INSTALL_DIR="+dir)
			out, e := cmd.CombinedOutput()
			if bad {
				if e == nil {
					t.Fatal("accepted bad checksum")
				}
				if _, e = os.Stat(filepath.Join(dir, "al")); !os.IsNotExist(e) {
					t.Fatal("published unverified executable")
				}
				return
			}
			if e != nil {
				t.Fatalf("%v %s", e, out)
			}
			got, e := exec.Command(filepath.Join(dir, "al"), "--version").CombinedOutput()
			if e != nil || !strings.Contains(string(got), "al version test") {
				t.Fatalf("%s %v", got, e)
			}
		})
	}
}
