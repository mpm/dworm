package host

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInjectionCleansTemporaryPayload(t *testing.T) {
	for _, failure := range []string{"", "copy", "publish"} {
		t.Run("failure="+failure, func(t *testing.T) {
			dir := t.TempDir()
			log := filepath.Join(dir, "calls")
			// The started endpoint only drains stdin until Close; yamux
			// initialization does not need an endpoint handshake. This isolates
			// copying and staging. (Exiting immediately, or closing stdout as
			// `exec cat >/dev/null` would, races with opening the control
			// stream.)
			script := `#!/bin/sh
printf '%s\n' "$*" >> "$DOCKER_CALLS"
case "$1" in
inspect) echo sha256:selected-image ;;
image) echo linux/arm64 ;;
cp) [ "$FAIL_STAGE" != copy ] ;;
exec)
  if [ "$2" = -i ]; then cat >/dev/null; exit 0; fi
  case "$*" in *"mv -f"*) [ "$FAIL_STAGE" != publish ] ;; esac
  ;;
esac
`
			if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("DOCKER_CALLS", log)
			t.Setenv("FAIL_STAGE", failure)
			t.Setenv("TMPDIR", dir)
			e := NewEndpointManager("fixture-container", io.Discard)
			err := e.InjectAndStart()
			e.Close()
			if (err != nil) != (failure != "") {
				t.Fatalf("injection error: %v", err)
			}
			entries, _ := filepath.Glob(filepath.Join(dir, "dworm-endpoint-*"))
			if len(entries) != 0 {
				t.Fatalf("temporary payloads remain: %v", entries)
			}
			calls, _ := os.ReadFile(log)
			text := string(calls)
			if !strings.Contains(text, "image inspect --format {{.Os}}/{{.Architecture}} sha256:selected-image") {
				t.Fatal(text)
			}
			// docker cp keeps the host UID, which may differ from the
			// container user's: staging, publishing and cleanup run as root.
			if !strings.Contains(text, "exec -u 0 fixture-container rm -f /tmp/dworm_endpoint.dworm-endpoint-") {
				t.Fatal("root staging cleanup missing: " + text)
			}
			if failure == "copy" {
				return
			}
			publish := `exec -u 0 fixture-container sh -c chown 0:0 "$1" && chmod 0755 "$1" && mv -f "$1" "$2" sh /tmp/dworm_endpoint.dworm-endpoint-`
			if !strings.HasSuffix(lineContaining(text, publish), " /tmp/dworm_endpoint") {
				t.Fatal("root publish (chown, chmod, atomic mv) missing: " + text)
			}
			for _, line := range strings.Split(text, "\n") {
				if strings.HasPrefix(line, "exec ") && !strings.HasPrefix(line, "exec -u 0 ") && line != "exec -i fixture-container /tmp/dworm_endpoint" {
					t.Fatal("container call not as root: " + line)
				}
			}
			if failure == "" && !strings.Contains(text, "\nexec -i fixture-container /tmp/dworm_endpoint\n") {
				// The endpoint itself runs as the container's default user.
				t.Fatal("endpoint not started as default user: " + text)
			}
		})
	}
}

func lineContaining(text, sub string) string {
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, sub) {
			return line
		}
	}
	return ""
}
