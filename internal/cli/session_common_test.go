package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
)

func TestAmbiguousServicesListNamesAndIDs(t *testing.T) {
	for _, ref := range []string{"gmail", "gmail.googleapis.com", "Shared name"} {
		t.Run(ref, func(t *testing.T) {
			services := []api.Service{
				{ID: "svc_work", Name: "Gmail work", App: new("gmail"), Hosts: []string{"gmail.googleapis.com"}},
				{ID: "svc_home", Name: "Gmail home", App: new("gmail"), Hosts: []string{"gmail.googleapis.com"}},
			}
			if ref == "Shared name" {
				services[0].Name, services[1].Name = ref, ref
			}
			_, err := pickService(services, ref)
			ce, ok := errors.AsType[*cliError](err)
			if !ok || ce.code != exitcode.CodeConflict || ce.action != "name the service by its id" {
				t.Fatalf("error = %v", err)
			}
			for _, s := range services {
				if !strings.Contains(ce.msg, s.Name+" ("+s.ID+")") {
					t.Fatalf("candidate missing: %s", ce.msg)
				}
			}
			if got, err := pickService(services, "svc_home"); err != nil || got.ID != "svc_home" {
				t.Fatalf("id did not choose one: %v", err)
			}
		})
	}
}
