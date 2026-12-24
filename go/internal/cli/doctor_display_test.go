package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/doctor"
	"github.com/aodianyun/flashcli/go/internal/paths"
)

func TestDoctorHumanReportAbbreviatesHomeAnchors(t *testing.T) {
	home := paths.UserHome()
	report := doctor.Report{Home: home, FlashcliHome: paths.Home()}
	var out bytes.Buffer
	if writeDoctorReport(&out, report) {
		t.Fatal("a report with no required checks must not be marked failed")
	}
	text := out.String()
	if !strings.Contains(text, "home         ~") {
		t.Fatalf("home anchor was not abbreviated: %q", text)
	}
	if home != "" && home != "/" && strings.Contains(text, home) {
		t.Fatalf("human output leaked the absolute user home %q: %q", home, text)
	}
}
