package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
)

// namePattern keeps <env>-<svc>-… names within AWS's 32-character limit.
var namePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,19}$`)

func checkCatalogCmd(args []string) error {
	if err := parseFlags(flag.NewFlagSet("check-catalog", flag.ContinueOnError), args, nil); err != nil {
		return err
	}
	problems, err := checkCatalog("services")
	if err != nil {
		return err
	}
	for _, p := range problems {
		fmt.Fprintln(os.Stderr, p)
	}
	if len(problems) > 0 {
		return fmt.Errorf("%d catalog problems", len(problems))
	}
	return nil
}

// checkCatalog returns every problem in the catalog under root. The error is
// for a catalog it can't read.
func checkCatalog(root string) ([]string, error) {
	services, err := readServices(root)
	if err != nil {
		return nil, err
	}
	var sh shared
	if err := readJSON(filepath.Join(root, "shared.json"), &sh); err != nil {
		return nil, err
	}

	var problems []string
	add := func(format string, a ...any) { problems = append(problems, fmt.Sprintf(format, a...)) }

	for _, inst := range slices.Sorted(maps.Keys(sh.DBInstances)) {
		if !namePattern.MatchString(inst) {
			add("db_instances.%s: name must match %s", inst, namePattern)
		}
		for _, env := range cellEnvs {
			if err := sh.DBInstances[inst].envError(env); err != nil {
				add("db_instances.%s: %v", inst, err)
			}
		}
	}

	priorities := map[int]string{}
	for _, name := range slices.Sorted(maps.Keys(services)) {
		svc := services[name]
		if !namePattern.MatchString(name) {
			add("%s: name must match %s", name, namePattern)
		}
		for _, env := range cellEnvs {
			if err := svc.envError(env); err != nil {
				add("%s: %v", name, err)
			}
		}
		for _, c := range svc.Callers {
			if _, ok := services[c]; !ok {
				add("%s: caller %s is not a service", name, c)
			}
		}
		if _, ok := sh.DBInstances[svc.DBInstance]; svc.DBInstance != "" && !ok {
			add("%s: db_instance %s is not an instance", name, svc.DBInstance)
		}
		if (len(svc.PublicPaths) > 0 || len(svc.Callers) > 0) && svc.Priority == 0 {
			add("%s: has public_paths or callers but no priority", name)
		}
		if svc.Priority != 0 {
			if other, ok := priorities[svc.Priority]; ok {
				add("%s: priority %d is also %s's", name, svc.Priority, other)
			}
			priorities[svc.Priority] = name
		}

		taskdefs := filepath.Join(root, name, "taskdefs")
		hasMain, err := exists(filepath.Join(taskdefs, name+".json"))
		if err != nil {
			return nil, err
		}
		if !hasMain {
			add("%s: no taskdefs/%s.json", name, name)
		}
		hasMigrate, err := exists(filepath.Join(taskdefs, name+"-migrate.json"))
		if err != nil {
			return nil, err
		}
		if hasMigrate != (svc.DBInstance != "") {
			add("%s: needs taskdefs/%s-migrate.json if and only if it sets db_instance", name, name)
		}
	}

	for _, q := range slices.Sorted(maps.Keys(sh.Queues)) {
		for _, s := range append([]string{sh.Queues[q].Consumer}, sh.Queues[q].Producers...) {
			if _, ok := services[s]; !ok {
				add("queues.%s: %s is not a service", q, s)
			}
		}
	}
	return problems, nil
}

func exists(path string) (bool, error) {
	_, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// stack is one Terraform state of a cell root.
type stack struct {
	Env      string `json:"env"`
	Root     string `json:"root"`
	Key      string `json:"key"`
	Instance string `json:"instance,omitempty"`
	Service  string `json:"service,omitempty"`
}

func stacksCmd(args []string) error {
	if err := parseFlags(flag.NewFlagSet("stacks", flag.ContinueOnError), args, nil); err != nil {
		return err
	}
	s, err := stacks("services")
	if err != nil {
		return err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	fmt.Println(string(b))
	return nil
}

// stacks lists every state, per environment in apply order: platform, then
// the data instances, then the services.
func stacks(root string) ([]stack, error) {
	services, err := readServices(root)
	if err != nil {
		return nil, err
	}
	var sh shared
	if err := readJSON(filepath.Join(root, "shared.json"), &sh); err != nil {
		return nil, err
	}
	var s []stack
	for _, env := range cellEnvs {
		s = append(s, stack{Env: env, Root: "platform", Key: "platform.tfstate"})
		for _, inst := range slices.Sorted(maps.Keys(sh.DBInstances)) {
			s = append(s, stack{Env: env, Root: "data", Key: "data/" + inst + ".tfstate", Instance: inst})
		}
		for _, svc := range slices.Sorted(maps.Keys(services)) {
			s = append(s, stack{Env: env, Root: "service", Key: "service/" + svc + ".tfstate", Service: svc})
		}
	}
	return s, nil
}
