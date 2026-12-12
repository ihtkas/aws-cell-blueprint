package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	ecstypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
)

const (
	container = "app"
	// ECS limit on the size of a RunTask override.
	maxOverrideLen = 8192
)

var inputKey = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

type githubRun struct {
	runID, sha, actor string
}

func githubRunFromEnv() (githubRun, error) {
	g := githubRun{runID: os.Getenv("GITHUB_RUN_ID"), sha: os.Getenv("GITHUB_SHA"), actor: os.Getenv("GITHUB_ACTOR")}
	var missing []string
	for name, v := range map[string]string{"GITHUB_RUN_ID": g.runID, "GITHUB_SHA": g.sha, "GITHUB_ACTOR": g.actor} {
		if v == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return g, fmt.Errorf("not set: %s", strings.Join(missing, ", "))
	}
	return g, nil
}

// opsCommand builds the container command for an ops job from the workflow's
// inputs, a JSON object of string, number or bool values.
func opsCommand(job, inputs string) ([]string, error) {
	dec := json.NewDecoder(strings.NewReader(inputs))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("OPS_INPUTS: %w", err)
	}
	delete(m, "environment")
	cmd := []string{"ops", job}
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if !inputKey.MatchString(k) {
			return nil, fmt.Errorf("input key %q does not match %s", k, inputKey)
		}
		var v string
		switch x := m[k].(type) {
		case string:
			v = x
		case json.Number:
			v = x.String()
		case bool:
			v = strconv.FormatBool(x)
		default:
			return nil, fmt.Errorf("input %s: want a string, number or bool", k)
		}
		cmd = append(cmd, "--"+k+"="+v)
	}
	// The override as RunTask sends it.
	type override struct {
		Name    string   `json:"name"`
		Command []string `json:"command"`
	}
	b, err := json.Marshal(struct {
		ContainerOverrides []override `json:"containerOverrides"`
	}{[]override{{container, cmd}}})
	if err != nil {
		return nil, err
	}
	if len(b) > maxOverrideLen {
		return nil, fmt.Errorf("override is %d characters, over the ECS limit of %d", len(b), maxOverrideLen)
	}
	return cmd, nil
}

// taskOutcome reads a stopped task. ran is true when the app container has an
// exit code, so it has logs; err is non-nil unless that code is 0.
func taskOutcome(t ecstypes.Task) (ran bool, err error) {
	for _, c := range t.Containers {
		if aws.ToString(c.Name) != container {
			continue
		}
		if c.ExitCode == nil {
			return false, fmt.Errorf("container %s has no exit code: %s", container, aws.ToString(t.StoppedReason))
		}
		if *c.ExitCode != 0 {
			return true, fmt.Errorf("container %s exited %d: %s", container, *c.ExitCode, aws.ToString(t.StoppedReason))
		}
		return true, nil
	}
	return false, fmt.Errorf("task has no container %s: %s", container, aws.ToString(t.StoppedReason))
}

func tagValue(tags []ecstypes.Tag, key string) string {
	for _, t := range tags {
		if aws.ToString(t.Key) == key {
			return aws.ToString(t.Value)
		}
	}
	return ""
}

// runTask runs td once in the private subnets, waits for it to stop, prints
// its logs, and fails unless the app container exited 0.
func runTask(ctx context.Context, c *clients, cluster string, td *ecstypes.TaskDefinition, tags []ecstypes.Tag, command []string, gh githubRun) error {
	sgName := tagValue(tags, "cell:security-group")
	digest := tagValue(tags, "cell:image-digest")
	if sgName == "" || digest == "" {
		return fmt.Errorf("%s needs the tags cell:security-group and cell:image-digest", aws.ToString(td.TaskDefinitionArn))
	}
	subnets, err := c.ec2.DescribeSubnets(ctx, &ec2.DescribeSubnetsInput{
		Filters: []ec2types.Filter{{Name: aws.String("tag:cell:tier"), Values: []string{"private"}}},
	})
	if err != nil {
		return err
	}
	if len(subnets.Subnets) == 0 {
		return errors.New("no subnets tagged cell:tier=private")
	}
	var subnetIDs []string
	for _, s := range subnets.Subnets {
		subnetIDs = append(subnetIDs, aws.ToString(s.SubnetId))
	}
	sgs, err := c.ec2.DescribeSecurityGroups(ctx, &ec2.DescribeSecurityGroupsInput{
		Filters: []ec2types.Filter{{Name: aws.String("tag:Name"), Values: []string{sgName}}},
	})
	if err != nil {
		return err
	}
	if len(sgs.SecurityGroups) != 1 {
		return fmt.Errorf("%d security groups named %s, want 1", len(sgs.SecurityGroups), sgName)
	}

	in := &ecs.RunTaskInput{
		Cluster:        &cluster,
		TaskDefinition: td.TaskDefinitionArn,
		LaunchType:     ecstypes.LaunchTypeFargate,
		Count:          aws.Int32(1),
		NetworkConfiguration: &ecstypes.NetworkConfiguration{AwsvpcConfiguration: &ecstypes.AwsVpcConfiguration{
			Subnets:        subnetIDs,
			SecurityGroups: []string{aws.ToString(sgs.SecurityGroups[0].GroupId)},
			AssignPublicIp: ecstypes.AssignPublicIpDisabled,
		}},
		StartedBy: &gh.runID,
		Tags: []ecstypes.Tag{
			{Key: aws.String("cell:commit"), Value: &gh.sha},
			{Key: aws.String("cell:actor"), Value: &gh.actor},
			{Key: aws.String("cell:image-digest"), Value: &digest},
		},
	}
	if command != nil {
		in.Overrides = &ecstypes.TaskOverride{ContainerOverrides: []ecstypes.ContainerOverride{{Name: aws.String(container), Command: command}}}
	}
	out, err := c.ecs.RunTask(ctx, in)
	if err != nil {
		return err
	}
	if len(out.Tasks) != 1 {
		return fmt.Errorf("run task: %v", failureReasons(out.Failures))
	}
	taskArn := aws.ToString(out.Tasks[0].TaskArn)
	fmt.Println("started", taskArn)

	var task ecstypes.Task
	err = poll(ctx, func() (bool, error) {
		out, err := c.ecs.DescribeTasks(ctx, &ecs.DescribeTasksInput{Cluster: &cluster, Tasks: []string{taskArn}})
		if err != nil {
			return false, err
		}
		if len(out.Tasks) != 1 {
			return false, fmt.Errorf("describe task: %v", failureReasons(out.Failures))
		}
		task = out.Tasks[0]
		return aws.ToString(task.LastStatus) == "STOPPED", nil
	})
	if err != nil {
		return fmt.Errorf("waiting for %s: %w", taskArn, err)
	}
	ran, exitErr := taskOutcome(task)
	if ran {
		taskID := taskArn[strings.LastIndex(taskArn, "/")+1:]
		if err := printLogs(ctx, c.logs, "/ecs/"+aws.ToString(td.Family), "app/"+container+"/"+taskID); err != nil {
			return errors.Join(exitErr, fmt.Errorf("logs: %w", err))
		}
	}
	return exitErr
}

func printLogs(ctx context.Context, c logsAPI, group, stream string) error {
	in := &cloudwatchlogs.GetLogEventsInput{LogGroupName: &group, LogStreamName: &stream, StartFromHead: aws.Bool(true)}
	for {
		out, err := c.GetLogEvents(ctx, in)
		if err != nil {
			return err
		}
		for _, e := range out.Events {
			fmt.Println(aws.ToString(e.Message))
		}
		// The forward token stays the same once the end of the stream is reached.
		if in.NextToken != nil && aws.ToString(out.NextForwardToken) == *in.NextToken {
			return nil
		}
		in.NextToken = out.NextForwardToken
	}
}

func opsRunCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("ops-run", flag.ContinueOnError)
	env := fs.String("env", "", "environment")
	family := fs.String("family", "", "task definition family, without the environment")
	job := fs.String("job", "", "ops job to run; its inputs come from OPS_INPUTS")
	timeout := fs.Duration("timeout", 60*time.Minute, "how long the task may take")
	if err := parseFlags(fs, args, map[string]*string{"env": env, "family": family}); err != nil {
		return err
	}
	gh, err := githubRunFromEnv()
	if err != nil {
		return err
	}
	var command []string
	if *job != "" {
		inputs, ok := os.LookupEnv("OPS_INPUTS")
		if !ok {
			return errors.New("OPS_INPUTS is not set")
		}
		if command, err = opsCommand(*job, inputs); err != nil {
			return err
		}
	}
	c, err := newClients(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	out, err := c.ecs.DescribeTaskDefinition(ctx, &ecs.DescribeTaskDefinitionInput{
		TaskDefinition: aws.String(*env + "-" + *family),
		Include:        []ecstypes.TaskDefinitionField{ecstypes.TaskDefinitionFieldTags},
	})
	if err != nil {
		return err
	}
	return runTask(ctx, c, *env+"-cell", out.TaskDefinition, out.Tags, command, gh)
}
