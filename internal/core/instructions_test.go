package core

import (
	"strings"
	"testing"

	"github.com/sparkstonepdx/nook/internal/config"
)

func TestInstructionsNoToken(t *testing.T) {
	full := Instructions("blog", "nook_secret", "")
	if !strings.Contains(full, "nook_secret") || !strings.Contains(full, "1. Deploy token") {
		t.Fatal("full instructions lost the token section")
	}
	rest := InstructionsNoToken("blog", "")
	if strings.Contains(rest, "Deploy token") || strings.Contains(rest, "nook_") || strings.Contains(rest, "nook:") {
		t.Fatalf("token section left in:\n%s", rest)
	}
	if !strings.Contains(rest, "1. Workflow") || !strings.Contains(rest, "4. Shared services") {
		t.Fatalf("sections not renumbered:\n%s", rest)
	}
}

func TestInstructionsLinkToTheDocs(t *testing.T) {
	host := strings.TrimSuffix(DeployBase(config.Load()), "/api/v1/sites/")
	if text := Instructions("blog", "nook_secret", ""); !strings.Contains(text, "\n"+host+"/llms.txt lists the docs") {
		t.Fatalf("the docs are at %s/llms.txt:\n%s", host, text)
	}
}
