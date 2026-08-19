package dryrun

import (
	"errors"
	"testing"

	"github.com/awrenn/vm/internal/clients/packer"
)

func TestClientRecordsBuildAndArtifact(t *testing.T) {
	artifact := packer.Artifact{DiskPath: "/output/disk.qcow2", Format: "qcow2"}
	client := New(artifact)
	request := packer.BuildRequest{Directory: "/build", Variables: map[string]string{"release": "stable"}}
	got, err := client.Build(t.Context(), request)
	if err != nil || got != artifact {
		t.Fatalf("Build = %#v, %v", got, err)
	}
	actions := client.Actions()
	if len(actions) != 1 || actions[0].Operation != packer.OperationBuild || actions[0].Request.Directory != "/build" || actions[0].Request.Variables["release"] != "stable" {
		t.Fatalf("actions = %#v", actions)
	}
	if client.Artifacts()["/build"] != artifact {
		t.Fatalf("artifacts = %#v", client.Artifacts())
	}
}

func TestClientInjectsFailuresBeforeAndAfterEffects(t *testing.T) {
	before := errors.New("build rejected")
	after := errors.New("build result ambiguous")
	client := New(packer.Artifact{DiskPath: "/output/disk.qcow2"})
	client.AddFault(Fault{Occurrence: 1, Point: BeforeEffect, Err: before})
	client.AddFault(Fault{Occurrence: 2, Point: AfterEffect, Err: after})
	if _, err := client.Build(t.Context(), packer.BuildRequest{Directory: "/first"}); !errors.Is(err, before) {
		t.Fatalf("first error = %v", err)
	}
	if _, ok := client.Artifacts()["/first"]; ok {
		t.Fatal("before-effect fault recorded an artifact")
	}
	if _, err := client.Build(t.Context(), packer.BuildRequest{Directory: "/second"}); !errors.Is(err, after) {
		t.Fatalf("second error = %v", err)
	}
	if _, ok := client.Artifacts()["/second"]; !ok {
		t.Fatal("after-effect fault did not preserve the artifact")
	}
}
