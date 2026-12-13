package main

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	ecstypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
)

// TestPlanDeploy renders every real template, for both environments, from the
// real catalog.
func TestPlanDeploy(t *testing.T) {
	const root = "../../services"
	services, err := readServices(root)
	if err != nil {
		t.Fatal(err)
	}
	images := append(slices.Sorted(maps.Keys(services)), "db-bootstrap")
	for _, env := range []string{"staging", "prod"} {
		for _, image := range images {
			data := templateData{Env: env, AccountID: "123456789012", Region: "ap-southeast-1", Image: "img@sha256:abc", InternalDomain: "internal.example.com"}
			if _, err := planDeploy(root, image, data); err != nil {
				t.Errorf("%s %s: %v", env, image, err)
			}
		}
	}

	if _, err := planDeploy(root, "orders", templateData{Env: "dev"}); err == nil {
		t.Error("env missing from service.json: want error")
	}
	noCPU := t.TempDir()
	writeFile(t, noCPU, "orders/service.json", `{"port": 8080, "envs": {"staging": {"memory": 512, "desired_count": 1}}}`)
	writeFile(t, noCPU, "orders/taskdefs/orders.json", `{}`)
	if _, err := planDeploy(noCPU, "orders", templateData{Env: "staging"}); err == nil {
		t.Error("cpu missing from the env entry: want error")
	}
	if _, err := renderTaskDef(`{"family":"x"}{"family":"y"}`, templateData{}); err == nil {
		t.Error("trailing JSON: want error")
	}
}

func TestPlanDBBootstrap(t *testing.T) {
	root := t.TempDir()
	write := func(path, content string) { writeFile(t, root, path, content) }
	envs := `{"staging": {"instance_class": "db.t4g.micro", "allocated_storage": 20}}`
	write("shared.json", `{"db_instances": {"a": {"envs": `+envs+`}, "b": {"envs": `+envs+`}}}`)
	for svc, inst := range map[string]string{"orders": "a", "billing": "a", "search": "b"} {
		write(svc+"/service.json", `{"port": 8080, "db_instance": "`+inst+`", "envs": {}}`)
	}
	write("db-bootstrap/taskdef.json", `{"containerDefinitions": [{"name": "app", "environment": [{"name": "SERVICES", "value": "{{.Services}}"}]}]}`)

	p, err := planDeploy(root, "db-bootstrap", templateData{Env: "staging"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range p.families {
		got[aws.ToString(f.in.Family)+" "+tagValue(f.in.Tags, "cell:component")] = aws.ToString(f.in.ContainerDefinitions[0].Environment[0].Value)
	}
	want := map[string]string{"staging-db-bootstrap-a db-a": "billing,orders", "staging-db-bootstrap-b db-b": "search"}
	if !maps.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestOpsCommand(t *testing.T) {
	cmd, err := opsCommand("backfill", `{"environment":"prod","to":"2026-02-01","dry_run":true,"batch":500}`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"ops", "backfill", "--batch=500", "--dry_run=true", "--to=2026-02-01"}
	if !slices.Equal(cmd, want) {
		t.Errorf("got %q, want %q", cmd, want)
	}

	for name, inputs := range map[string]string{
		"bad key":   `{"Bad-Key":"x"}`,
		"object":    `{"a":{"b":1}}`,
		"too large": `{"a":"` + strings.Repeat("x", maxOverrideLen) + `"}`,
	} {
		if _, err := opsCommand("backfill", inputs); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestRolloutDone(t *testing.T) {
	const arn = "arn:td:2"
	for _, tc := range []struct {
		state   ecstypes.DeploymentRolloutState
		done    bool
		wantErr bool
	}{
		{ecstypes.DeploymentRolloutStateCompleted, true, false},
		{ecstypes.DeploymentRolloutStateFailed, false, true},
		{ecstypes.DeploymentRolloutStateInProgress, false, false},
	} {
		ds := []ecstypes.Deployment{
			{TaskDefinition: aws.String("arn:td:1"), RolloutState: ecstypes.DeploymentRolloutStateCompleted},
			{TaskDefinition: aws.String(arn), RolloutState: tc.state},
		}
		done, err := rolloutDone(ds, arn)
		if done != tc.done || (err != nil) != tc.wantErr {
			t.Errorf("%s: got %v, %v", tc.state, done, err)
		}
	}
}

func TestTaskOutcome(t *testing.T) {
	task := func(code *int32) ecstypes.Task {
		return ecstypes.Task{Containers: []ecstypes.Container{{Name: aws.String("app"), ExitCode: code}}}
	}
	for _, tc := range []struct {
		name    string
		code    *int32
		ran     bool
		wantErr bool
	}{
		{"zero", aws.Int32(0), true, false},
		{"non-zero", aws.Int32(1), true, true},
		{"missing", nil, false, true},
	} {
		ran, err := taskOutcome(task(tc.code))
		if ran != tc.ran || (err != nil) != tc.wantErr {
			t.Errorf("%s: got %v, %v", tc.name, ran, err)
		}
	}
}

func writeFile(t *testing.T, root, path, content string) {
	t.Helper()
	path = filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
