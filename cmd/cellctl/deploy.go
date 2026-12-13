package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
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
	timeout := fs.Duration("timeout", 30*time.Minute, "how long the whole deploy may take")
	if err := parseFlags(fs, args, map[string]*string{"env": env, "image": image, "tag": tag}); err != nil {
		return err
	}
	gh, err := githubRunFromEnv()
	if err != nil {
		return err
	}
	internalDomain := os.Getenv("INTERNAL_DOMAIN")
	if internalDomain == "" {
		return errors.New("INTERNAL_DOMAIN is not set")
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

	// Render every family before registering any, so a bad template
	// registers nothing.
	plan, err := planDeploy("services", *image, templateData{
		Env:            *env,
		AccountID:      c.account,
		Region:         c.region,
		Image:          fmt.Sprintf("%s.dkr.ecr.%s.amazonaws.com/%s@%s", c.account, c.region, repo, digest),
		InternalDomain: internalDomain,
	})
	if err != nil {
		return err
	}
	var serviceArn string
	var migrate *ecs.RegisterTaskDefinitionOutput
	for _, f := range plan.families {
		f.in.Tags = append(f.in.Tags, ecsTag("cell:image-digest", digest))
		out, err := c.ecs.RegisterTaskDefinition(ctx, f.in)
		if err != nil {
			return fmt.Errorf("family %s: %w", f.name, err)
		}
		fmt.Println("registered", aws.ToString(out.TaskDefinition.TaskDefinitionArn))
		switch f.name {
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
	if plan.desiredCount == nil {
		return nil
	}
	upd, err := c.ecs.UpdateService(ctx, &ecs.UpdateServiceInput{
		Cluster:        &cluster,
		Service:        image,
		TaskDefinition: &serviceArn,
		DesiredCount:   plan.desiredCount,
	})
	if err != nil {
		return err
	}
	if upd.Service == nil {
		return fmt.Errorf("update of service %s returned no service", *image)
	}
	done, err = rolloutDone(upd.Service.Deployments, serviceArn)
	if err != nil {
		return fmt.Errorf("rollout of %s: %w", *image, err)
	}
	if done {
		fmt.Println("rollout complete:", serviceArn)
		return nil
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

func failureReasons(fs []ecstypes.Failure) []string {
	var r []string
	for _, f := range fs {
		r = append(r, aws.ToString(f.Arn)+": "+aws.ToString(f.Reason))
	}
	return r
}
