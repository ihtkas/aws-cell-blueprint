package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/template"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	ecstypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
)

// cellEnvs are the environments every service and instance must define.
var cellEnvs = []string{"staging", "prod"}

// service is services/<svc>/service.json. cellctl doesn't read port and
// secret_parts; they are declared so that strict decoding accepts them.
type service struct {
	Port        int                   `json:"port"`
	Priority    int                   `json:"priority"`
	PublicPaths []string              `json:"public_paths"`
	Callers     []string              `json:"callers"`
	DBInstance  string                `json:"db_instance"`
	SecretParts int                   `json:"secret_parts"`
	Envs        map[string]serviceEnv `json:"envs"`
}

type serviceEnv struct {
	CPU    int `json:"cpu"`
	Memory int `json:"memory"`
	// A pointer, because 0 is a valid count and a missing one is an error.
	DesiredCount *int32 `json:"desired_count"`
}

// envError reports what envs.<env> lacks, or nil.
func (s service) envError(env string) error {
	e, ok := s.Envs[env]
	if !ok {
		return fmt.Errorf("no envs.%s", env)
	}
	if e.CPU == 0 || e.Memory == 0 || e.DesiredCount == nil {
		return fmt.Errorf("envs.%s needs cpu, memory and desired_count", env)
	}
	return nil
}

// shared is services/shared.json.
type shared struct {
	DBInstances map[string]dbInstance `json:"db_instances"`
	Queues      map[string]struct {
		Consumer          string   `json:"consumer"`
		Producers         []string `json:"producers"`
		VisibilityTimeout int      `json:"visibility_timeout"`
	} `json:"queues"`
}

type dbInstance struct {
	Envs map[string]struct {
		InstanceClass    string `json:"instance_class"`
		AllocatedStorage int    `json:"allocated_storage"`
	} `json:"envs"`
}

// envError reports what envs.<env> lacks, or nil.
func (d dbInstance) envError(env string) error {
	e, ok := d.Envs[env]
	if !ok {
		return fmt.Errorf("no envs.%s", env)
	}
	if e.InstanceClass == "" || e.AllocatedStorage == 0 {
		return fmt.Errorf("envs.%s needs instance_class and allocated_storage", env)
	}
	return nil
}

type templateData struct {
	Env            string
	AccountID      string
	Region         string
	Image          string
	InternalDomain string
	CPU            string
	Memory         string
	Instance       string
	Services       string
}

type family struct {
	name string // without the environment prefix
	in   *ecs.RegisterTaskDefinitionInput
}

type deployPlan struct {
	families []family
	// nil for db-bootstrap, which has no ECS service.
	desiredCount *int32
}

// planDeploy renders every family of image from the catalog under root.
// data carries the fields common to all families.
func planDeploy(root, image string, data templateData) (deployPlan, error) {
	if image == "db-bootstrap" {
		return planDBBootstrap(root, data)
	}
	path := filepath.Join(root, image, "service.json")
	var svc service
	if err := readJSON(path, &svc); err != nil {
		return deployPlan{}, err
	}
	if err := svc.envError(data.Env); err != nil {
		return deployPlan{}, fmt.Errorf("%s: %w", path, err)
	}
	e := svc.Envs[data.Env]
	data.CPU, data.Memory = strconv.Itoa(e.CPU), strconv.Itoa(e.Memory)

	paths, err := filepath.Glob(filepath.Join(root, image, "taskdefs", "*.json"))
	if err != nil {
		return deployPlan{}, err
	}
	p := deployPlan{desiredCount: e.DesiredCount}
	for _, path := range paths {
		name := strings.TrimSuffix(filepath.Base(path), ".json")
		in, err := renderFile(path, data)
		if err != nil {
			return deployPlan{}, err
		}
		in.Family = aws.String(data.Env + "-" + name)
		in.Tags = append(in.Tags, ecsTag("cell:env", data.Env), ecsTag("cell:service", image))
		p.families = append(p.families, family{name, in})
	}
	if !slices.ContainsFunc(p.families, func(f family) bool { return f.name == image }) {
		return deployPlan{}, fmt.Errorf("no template %s", filepath.Join(root, image, "taskdefs", image+".json"))
	}
	return p, nil
}

// planDBBootstrap renders one db-bootstrap family per database instance.
func planDBBootstrap(root string, data templateData) (deployPlan, error) {
	sharedPath := filepath.Join(root, "shared.json")
	var sh shared
	if err := readJSON(sharedPath, &sh); err != nil {
		return deployPlan{}, err
	}
	services, err := readServices(root)
	if err != nil {
		return deployPlan{}, err
	}
	var p deployPlan
	for _, inst := range slices.Sorted(maps.Keys(sh.DBInstances)) {
		if err := sh.DBInstances[inst].envError(data.Env); err != nil {
			return deployPlan{}, fmt.Errorf("%s: db_instances.%s: %w", sharedPath, inst, err)
		}
		var on []string
		for _, name := range slices.Sorted(maps.Keys(services)) {
			if services[name].DBInstance == inst {
				on = append(on, name)
			}
		}
		d := data
		d.Instance, d.Services = inst, strings.Join(on, ",")
		in, err := renderFile(filepath.Join(root, "db-bootstrap", "taskdef.json"), d)
		if err != nil {
			return deployPlan{}, err
		}
		name := "db-bootstrap-" + inst
		in.Family = aws.String(data.Env + "-" + name)
		in.Tags = append(in.Tags, ecsTag("cell:env", data.Env), ecsTag("cell:service", "shared"), ecsTag("cell:component", "db-"+inst))
		p.families = append(p.families, family{name, in})
	}
	return p, nil
}

// readServices reads every services/<svc>/service.json, keyed by <svc>.
func readServices(root string) (map[string]service, error) {
	paths, err := filepath.Glob(filepath.Join(root, "*", "service.json"))
	if err != nil {
		return nil, err
	}
	m := make(map[string]service, len(paths))
	for _, path := range paths {
		var s service
		if err := readJSON(path, &s); err != nil {
			return nil, err
		}
		m[filepath.Base(filepath.Dir(path))] = s
	}
	return m, nil
}

func renderFile(path string, data templateData) (*ecs.RegisterTaskDefinitionInput, error) {
	text, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	in, err := renderTaskDef(string(text), data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return in, nil
}

// renderTaskDef executes a task definition template and decodes it into the
// SDK input. The SDK structs have no JSON tags; encoding/json matches the
// API's camelCase names to the Go fields case-insensitively.
func renderTaskDef(text string, data templateData) (*ecs.RegisterTaskDefinitionInput, error) {
	t, err := template.New("taskdef").Parse(text)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return nil, err
	}
	var in ecs.RegisterTaskDefinitionInput
	if err := decodeStrict(&buf, &in); err != nil {
		return nil, err
	}
	return &in, nil
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := decodeStrict(bytes.NewReader(b), v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// decodeStrict decodes exactly one JSON value into v, rejecting unknown
// fields and anything after the value.
func decodeStrict(r io.Reader, v any) error {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return errors.New("unexpected data after the JSON value")
	}
	return nil
}

func ecsTag(key, value string) ecstypes.Tag {
	return ecstypes.Tag{Key: &key, Value: &value}
}
