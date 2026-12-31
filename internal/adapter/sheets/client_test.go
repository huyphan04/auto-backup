package sheets

import (
	"strings"
	"testing"
)

func TestClientRejectsInsecureHTTPByDefault(t *testing.T) {
	c := NewClient()
	_, err := c.ListProjects("http://script.google.com/macros/s/abc/exec", "c1", "tok")
	if err == nil || !strings.Contains(err.Error(), "https://") {
		t.Fatalf("expected https:// error, got: %v", err)
	}
}
