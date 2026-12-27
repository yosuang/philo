package api_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenAPIZeroDrift(t *testing.T) {
	t.Parallel()
	specBytes, err := os.ReadFile("openapi.yaml")
	if err != nil {
		t.Fatalf("read openapi.yaml: %v", err)
	}
	if strings.Contains(string(specBytes), "x-go-type: protocol.") {
		t.Fatalf("api/openapi.yaml must not bypass codegen with x-go-type: protocol.*")
	}

	oapiBin, err := exec.LookPath("oapi-codegen")
	if err != nil {
		t.Fatalf("oapi-codegen not found in PATH; run `mise install`")
	}

	checks := []struct {
		name string
		cmd  []string
		want string
	}{
		{
			name: "pkg/protocol/types.gen.go",
			cmd:  []string{oapiBin, "-config", "oapi-codegen-protocol.yaml", "openapi.yaml"},
			want: filepath.Join("..", "pkg", "protocol", "types.gen.go"),
		},
		{
			name: "internal/server/api.gen.go",
			cmd:  []string{oapiBin, "-config", "oapi-codegen.yaml", "openapi.yaml"},
			want: filepath.Join("..", "internal", "server", "api.gen.go"),
		},
	}

	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cmd := exec.CommandContext(t.Context(), tc.cmd[0], tc.cmd[1:]...)
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("run %v: %v\n%s", tc.cmd, err, stderr.String())
			}

			got, err := os.ReadFile(tc.want)
			if err != nil {
				t.Fatalf("read %s: %v", tc.want, err)
			}
			if !bytes.Equal(got, stdout.Bytes()) {
				t.Fatalf("%s is out of sync with api/openapi.yaml; run `mise run gen:api`", tc.name)
			}
		})
	}
}
