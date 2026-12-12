package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"text/template"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ecr"
	ecrtypes "github.com/aws/aws-sdk-go-v2/service/ecr/types"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	ecstypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
)

// checkScan returns the image digest once the scan of repo:tag is complete
// with no critical findings. done is false while the scan is still running.
func checkScan(ctx context.Context, c ecrAPI, repo, tag string) (digest string, done bool, err error) {
	out, err := c.DescribeImageScanFindings(ctx, &ecr.DescribeImageScanFindingsInput{
		RepositoryName: &repo,
		ImageId:        &ecrtypes.ImageIdentifier{ImageTag: &tag},
	})
	if err != nil {
		return "", false, err
	}
	if out.ImageScanStatus == nil {
		return "", false, errors.New("no scan status")
	}
	switch s := out.ImageScanStatus.Status; s {
	case ecrtypes.ScanStatusPending, ecrtypes.ScanStatusInProgress:
		return "", false, nil
	case ecrtypes.ScanStatusComplete:
	default:
		return "", false, fmt.Errorf("scan status %s: %s", s, aws.ToString(out.ImageScanStatus.Description))
	}
	if out.ImageScanFindings == nil {
		return "", false, errors.New("scan is complete but has no findings summary")
	}
	if n := out.ImageScanFindings.FindingSeverityCounts["CRITICAL"]; n > 0 {
		return "", false, fmt.Errorf("%d critical findings", n)
	}
	if out.ImageId == nil || aws.ToString(out.ImageId.ImageDigest) == "" {
		return "", false, errors.New("scan findings carry no image digest")
	}
	return aws.ToString(out.ImageId.ImageDigest), true, nil
}

type deployFile struct {
	Vars   map[string]string     `json:"vars"`
	Images map[string]imageEntry `json:"images"`
}

type imageEntry struct {
	Families     []string `json:"families"`
	DesiredCount *int32   `json:"desired_count"`
}

type templateData struct {
	Env       string
	AccountID string
	Region    string
	Image     string
	Vars      map[string]string
}

// renderTaskDef executes a task definition template and decodes it into the
// SDK input. The SDK structs have no JSON tags; encoding/json matches the
// API's camelCase names to the Go fields case-insensitively.
func renderTaskDef(text string, data templateData) (*ecs.RegisterTaskDefinitionInput, error) {
	t, err := template.New("taskdef").Option("missingkey=error").Parse(text)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(&buf)
	dec.DisallowUnknownFields()
	var in ecs.RegisterTaskDefinitionInput
	if err := dec.Decode(&in); err != nil {
		return nil, err
	}
	return &in, nil
}

// rolloutDone reports whether the deployment running taskDefArn has completed.
func rolloutDone(deployments []ecstypes.Deployment, taskDefArn string) (bool, error) {
	for _, d := range deployments {
		if aws.ToString(d.TaskDefinition) != taskDefArn {
			continue
		}
		switch d.RolloutState {
		case ecstypes.DeploymentRolloutStateCompleted:
			return true, nil
		case ecstypes.DeploymentRolloutStateFailed:
			return false, fmt.Errorf("deployment %s failed: %s", aws.ToString(d.Id), aws.ToString(d.RolloutStateReason))
		default:
			return false, nil
		}
	}
	return false, fmt.Errorf("no deployment runs %s", taskDefArn)
}

func deployCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("deploy", flag.ContinueOnError)
	env := fs.String("env", "", "environment")
	image := fs.String("image", "", "image name")
	tag := fs.String("tag", "", "image tag")
	deployPath := fs.String("deploy-file", "", "deploy file (default deploy/<env>.json)")
	taskdefs := fs.String("taskdefs", "deploy/taskdefs", "task definition templates")
	timeout := fs.Duration("timeout", 30*time.Minute, "how long the whole deploy may take")
	if err := parseFlags(fs, args, map[string]*string{"env": env, "image": image, "tag": tag}); err != nil {
		return err
	}
	if *deployPath == "" {
		*deployPath = filepath.Join("deploy", *env+".json")
	}
	gh, err := githubRunFromEnv()
	if err != nil {
		return err
	}
	df, err := readDeployFile(*deployPath)
	if err != nil {
		return err
	}
	entry, ok := df.Images[*image]
	if !ok {
		return fmt.Errorf("%s lists no image %q", *deployPath, *image)
	}
	c, err := newClients(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()

	repo := *env + "-" + *image
	digest, done, err := checkScan(ctx, c.ecr, repo, *tag)
	if err != nil {
		return fmt.Errorf("scan of %s:%s: %w", repo, *tag, err)
	}
	if !done {
		return fmt.Errorf("scan of %s:%s is not complete", repo, *tag)
	}

	data := templateData{
		Env:       *env,
		AccountID: c.account,
		Region:    c.region,
		Image:     fmt.Sprintf("%s.dkr.ecr.%s.amazonaws.com/%s@%s", c.account, c.region, repo, digest),
		Vars:      df.Vars,
	}
	var serviceArn string
	var migrate *ecs.RegisterTaskDefinitionOutput
	for _, family := range entry.Families {
		out, err := registerFamily(ctx, c.ecs, filepath.Join(*taskdefs, family+".json"), *env+"-"+family, digest, data)
		if err != nil {
			return fmt.Errorf("family %s: %w", family, err)
		}
		fmt.Println("registered", aws.ToString(out.TaskDefinition.TaskDefinitionArn))
		switch family {
		case *image:
			serviceArn = aws.ToString(out.TaskDefinition.TaskDefinitionArn)
		case *image + "-migrate":
			migrate = out
		}
	}

	cluster := *env + "-cell"
	if migrate != nil {
		if err := runTask(ctx, c, cluster, migrate.TaskDefinition, migrate.Tags, nil, gh); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}
	if entry.DesiredCount == nil {
		return nil
	}
	if serviceArn == "" {
		return fmt.Errorf("desired_count is set but family %s is not listed", *image)
	}
	if _, err := c.ecs.UpdateService(ctx, &ecs.UpdateServiceInput{
		Cluster:        &cluster,
		Service:        image,
		TaskDefinition: &serviceArn,
		DesiredCount:   entry.DesiredCount,
	}); err != nil {
		return err
	}
	err = poll(ctx, func() (bool, error) {
		out, err := c.ecs.DescribeServices(ctx, &ecs.DescribeServicesInput{Cluster: &cluster, Services: []string{*image}})
		if err != nil {
			return false, err
		}
		if len(out.Services) != 1 {
			return false, fmt.Errorf("service %s not found: %v", *image, failureReasons(out.Failures))
		}
		return rolloutDone(out.Services[0].Deployments, serviceArn)
	})
	if err != nil {
		return fmt.Errorf("rollout of %s: %w", *image, err)
	}
	fmt.Println("rollout complete:", serviceArn)
	return nil
}

func readDeployFile(path string) (deployFile, error) {
	var df deployFile
	b, err := os.ReadFile(path)
	if err != nil {
		return df, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&df); err != nil {
		return df, fmt.Errorf("%s: %w", path, err)
	}
	return df, nil
}

func registerFamily(ctx context.Context, c ecsAPI, path, family, digest string, data templateData) (*ecs.RegisterTaskDefinitionOutput, error) {
	text, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	in, err := renderTaskDef(string(text), data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	in.Family = &family
	in.Tags = append(in.Tags, ecstypes.Tag{Key: aws.String("cell:image-digest"), Value: &digest})
	return c.RegisterTaskDefinition(ctx, in)
}

func failureReasons(fs []ecstypes.Failure) []string {
	var r []string
	for _, f := range fs {
		r = append(r, aws.ToString(f.Arn)+": "+aws.ToString(f.Reason))
	}
	return r
}
