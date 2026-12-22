package setup

import (
	"os/user"
	"testing"
)

func TestEnsureAgentGroupCreatesMissingGroup(t *testing.T) {
	oldLookup, oldCreate := lookupGroup, createGroup
	t.Cleanup(func() {
		lookupGroup = oldLookup
		createGroup = oldCreate
	})
	groupExists := false
	lookupGroup = func(name string) (*user.Group, error) {
		if groupExists && name == "flashcli" {
			return &user.Group{Name: name, Gid: "999"}, nil
		}
		return nil, user.UnknownGroupError(name)
	}
	var created []string
	createGroup = func(name string) error {
		created = append(created, name)
		groupExists = true
		return nil
	}

	opts := Options{Agent: true, AgentControlFileGroup: "flashcli"}
	if err := ensureAgentGroup(opts); err != nil {
		t.Fatal(err)
	}
	if err := ensureAgentGroup(opts); err != nil {
		t.Fatal(err)
	}
	if len(created) != 1 || created[0] != "flashcli" {
		t.Fatalf("created groups = %v", created)
	}
}

func TestEnsureAgentGroupRejectsInvalidName(t *testing.T) {
	opts := Options{Agent: true, AgentControlFileGroup: "Flash CLI"}
	if err := ensureAgentGroup(opts); err == nil {
		t.Fatal("expected an invalid group name to fail")
	}
}
