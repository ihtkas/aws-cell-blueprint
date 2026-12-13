package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	testSvcEnvs  = `{"staging": {"cpu": 256, "memory": 512, "desired_count": 1}, "prod": {"cpu": 256, "memory": 512, "desired_count": 0}}`
	testInstEnvs = `{"staging": {"instance_class": "db.t4g.micro", "allocated_storage": 20}, "prod": {"instance_class": "db.t4g.micro", "allocated_storage": 20}}`
)

// writeCatalog writes a valid catalog: orders on instance main, called by
// billing, which consumes a queue orders produces to.
func writeCatalog(t *testing.T) string {
	root := t.TempDir()
	writeFile(t, root, "shared.json", `{"db_instances": {"main": {"envs": `+testInstEnvs+`}},
		"queues": {"events": {"consumer": "billing", "producers": ["orders"], "visibility_timeout": 60}}}`)
	writeFile(t, root, "orders/service.json", `{"port": 8080, "priority": 10, "callers": ["billing"], "db_instance": "main", "envs": `+testSvcEnvs+`}`)
	writeFile(t, root, "orders/taskdefs/orders.json", `{}`)
	writeFile(t, root, "orders/taskdefs/orders-migrate.json", `{}`)
	writeFile(t, root, "billing/service.json", `{"port": 8080, "envs": `+testSvcEnvs+`}`)
	writeFile(t, root, "billing/taskdefs/billing.json", `{}`)
	return root
}

func TestCheckCatalog(t *testing.T) {
	if problems, err := checkCatalog("../../services"); err != nil || len(problems) > 0 {
		t.Fatalf("real catalog: %v %q", err, problems)
	}

	for _, tc := range []struct {
		name   string
		mutate func(root string)
		want   string
	}{
		{"service name", func(root string) {
			writeFile(t, root, "Search/service.json", `{"port": 8080, "envs": `+testSvcEnvs+`}`)
			writeFile(t, root, "Search/taskdefs/Search.json", `{}`)
		}, "Search: name must match"},
		{"instance key", func(root string) {
			writeFile(t, root, "shared.json", `{"db_instances": {"main": {"envs": `+testInstEnvs+`}, "x": {"envs": `+testInstEnvs+`}},
				"queues": {"events": {"consumer": "billing", "producers": ["orders"], "visibility_timeout": 60}}}`)
		}, "db_instances.x: name must match"},
		{"service env", func(root string) {
			writeFile(t, root, "billing/service.json", `{"port": 8080, "envs": {"staging": {"cpu": 256, "memory": 512, "desired_count": 1}}}`)
		}, "billing: no envs.prod"},
		{"instance env", func(root string) {
			writeFile(t, root, "shared.json", `{"db_instances": {"main": {"envs": {"staging": {"allocated_storage": 20}, "prod": {"instance_class": "db.t4g.micro", "allocated_storage": 20}}}},
				"queues": {"events": {"consumer": "billing", "producers": ["orders"], "visibility_timeout": 60}}}`)
		}, "db_instances.main: envs.staging needs instance_class"},
		{"caller", func(root string) {
			writeFile(t, root, "orders/service.json", `{"port": 8080, "priority": 10, "callers": ["nobody"], "db_instance": "main", "envs": `+testSvcEnvs+`}`)
		}, "orders: caller nobody is not a service"},
		{"db_instance", func(root string) {
			writeFile(t, root, "orders/service.json", `{"port": 8080, "priority": 10, "callers": ["billing"], "db_instance": "other", "envs": `+testSvcEnvs+`}`)
		}, "orders: db_instance other is not an instance"},
		{"queue", func(root string) {
			writeFile(t, root, "shared.json", `{"db_instances": {"main": {"envs": `+testInstEnvs+`}},
				"queues": {"events": {"consumer": "billing", "producers": ["nobody"], "visibility_timeout": 60}}}`)
		}, "queues.events: nobody is not a service"},
		{"missing priority", func(root string) {
			writeFile(t, root, "billing/service.json", `{"port": 8080, "public_paths": ["/billing"], "envs": `+testSvcEnvs+`}`)
		}, "billing: has public_paths or callers but no priority"},
		{"duplicate priority", func(root string) {
			writeFile(t, root, "billing/service.json", `{"port": 8080, "priority": 10, "envs": `+testSvcEnvs+`}`)
		}, "priority 10 is also"},
		{"service taskdef", func(root string) {
			if err := os.Remove(filepath.Join(root, "billing/taskdefs/billing.json")); err != nil {
				t.Fatal(err)
			}
		}, "billing: no taskdefs/billing.json"},
		{"migrate taskdef", func(root string) {
			writeFile(t, root, "billing/taskdefs/billing-migrate.json", `{}`)
		}, "billing: needs taskdefs/billing-migrate.json if and only if it sets db_instance"},
	} {
		root := writeCatalog(t)
		tc.mutate(root)
		problems, err := checkCatalog(root)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(problems) != 1 || !strings.Contains(problems[0], tc.want) {
			t.Errorf("%s: got %q, want one problem containing %q", tc.name, problems, tc.want)
		}
	}
}

func TestStacks(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "shared.json", `{"db_instances": {"b": {"envs": {}}, "a": {"envs": {}}}}`)
	writeFile(t, root, "zeta/service.json", `{"port": 8080, "envs": {}}`)
	writeFile(t, root, "alpha/service.json", `{"port": 8080, "envs": {}}`)
	writeFile(t, root, "db-bootstrap/taskdef.json", `{}`)

	s, err := stacks(root)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"env":"staging","root":"platform","key":"platform.tfstate"},` +
		`{"env":"staging","root":"data","key":"data/a.tfstate","instance":"a"},` +
		`{"env":"staging","root":"data","key":"data/b.tfstate","instance":"b"},` +
		`{"env":"staging","root":"service","key":"service/alpha.tfstate","service":"alpha"},` +
		`{"env":"staging","root":"service","key":"service/zeta.tfstate","service":"zeta"},` +
		`{"env":"prod","root":"platform","key":"platform.tfstate"},` +
		`{"env":"prod","root":"data","key":"data/a.tfstate","instance":"a"},` +
		`{"env":"prod","root":"data","key":"data/b.tfstate","instance":"b"},` +
		`{"env":"prod","root":"service","key":"service/alpha.tfstate","service":"alpha"},` +
		`{"env":"prod","root":"service","key":"service/zeta.tfstate","service":"zeta"}]`
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
