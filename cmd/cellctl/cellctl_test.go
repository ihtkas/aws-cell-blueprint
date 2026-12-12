package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	ecstypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
)

func TestRenderTaskDef(t *testing.T) {
	const tmpl = `{
  "containerDefinitions": [{
    "name": "app",
    "image": "{{.Image}}",
    "environment": [{"name": "APP_ENV", "value": "{{.Env}}"}, {"name": "ORDERS_URL", "value": "https://orders.{{.Vars.InternalDomain}}"}]
  }],
  "cpu": "256",
  "tags": [{"key": "cell:security-group", "value": "{{.Env}}-orders"}]
}`
	data := templateData{Env: "staging", Image: "img@sha256:abc", Vars: map[string]string{"InternalDomain": "internal.example.com"}}

	in, err := renderTaskDef(tmpl, data)
	if err != nil {
		t.Fatal(err)
	}
	c := in.ContainerDefinitions[0]
	if aws.ToString(c.Image) != "img@sha256:abc" || aws.ToString(c.Environment[1].Value) != "https://orders.internal.example.com" || aws.ToString(in.Tags[0].Value) != "staging-orders" {
		t.Errorf("rendered %+v", in)
	}

	data.Vars = map[string]string{}
	if _, err := renderTaskDef(tmpl, data); err == nil {
		t.Error("missing var: want error")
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
