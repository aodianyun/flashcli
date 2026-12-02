package setup

import (
	"strings"
	"testing"
)

func TestRedactDiagnosticSecrets(t *testing.T) {
	input := "https://alice:secret@example.invalid/x Authorization: Bearer abc token=xyz password=hunter2 https://cdn.invalid/a?sig=signed-secret&se=2026-12-01 X-Amz-Security-Token=aws-secret"
	got := string(redactDiagnostic([]byte(input)))
	for _, secret := range []string{"alice:secret", "Bearer abc", "token=xyz", "password=hunter2", "signed-secret", "2026-12-01", "aws-secret"} {
		if strings.Contains(got, secret) {
			t.Errorf("diagnostic retained %q: %s", secret, got)
		}
	}
	for _, marker := range []string{"[REDACTED]"} {
		if !strings.Contains(got, marker) {
			t.Errorf("diagnostic missing redaction marker: %s", got)
		}
	}
}
