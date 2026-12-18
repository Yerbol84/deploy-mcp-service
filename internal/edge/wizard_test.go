package edge_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/aqplatform/iqdeploymcp/internal/edge"
)

func TestWizardQuick(t *testing.T) {
	var out bytes.Buffer
	d, err := edge.WizardCloudflare(strings.NewReader("2\n"), &out)
	if err != nil {
		t.Fatal(err)
	}
	if d.Mode != "quick-tunnel" {
		t.Fatalf("режим: %q", d.Mode)
	}
	if !strings.Contains(out.String(), "trycloudflare.com") {
		t.Fatal("нет подсказки про trycloudflare")
	}
}

func TestWizardCloudflare(t *testing.T) {
	var out bytes.Buffer
	// выбор 1, зона, поддомен, токен
	d, err := edge.WizardCloudflare(strings.NewReader("1\nexample.com\ndeploy-management\ncf-secret-token\n"), &out)
	if err != nil {
		t.Fatal(err)
	}
	if d.Mode != "cloudflare" || d.Hostname != "deploy-management.example.com" || d.APIToken != "cf-secret-token" {
		t.Fatalf("driver: %+v", d)
	}
	if strings.Contains(out.String(), "cf-secret-token") {
		t.Fatal("токен не должен печататься")
	}
}

func TestWizardNone(t *testing.T) {
	var out bytes.Buffer
	d, err := edge.WizardCloudflare(strings.NewReader("3\n"), &out)
	if err != nil || d.Mode != "none" {
		t.Fatalf("driver: %+v err=%v", d, err)
	}
}
