// Command cellctl holds the logic of the CI workflows: scan checks, deploys,
// ops runs, catalog checks and the list of Terraform states.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ecr"
	ecrtypes "github.com/aws/aws-sdk-go-v2/service/ecr/types"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	"github.com/aws/aws-sdk-go-v2/service/sts"
)

const pollInterval = 10 * time.Second

type ecrAPI interface {
	DescribeImageScanFindings(context.Context, *ecr.DescribeImageScanFindingsInput, ...func(*ecr.Options)) (*ecr.DescribeImageScanFindingsOutput, error)
}

type ecsAPI interface {
	RegisterTaskDefinition(context.Context, *ecs.RegisterTaskDefinitionInput, ...func(*ecs.Options)) (*ecs.RegisterTaskDefinitionOutput, error)
	DescribeTaskDefinition(context.Context, *ecs.DescribeTaskDefinitionInput, ...func(*ecs.Options)) (*ecs.DescribeTaskDefinitionOutput, error)
	RunTask(context.Context, *ecs.RunTaskInput, ...func(*ecs.Options)) (*ecs.RunTaskOutput, error)
	DescribeTasks(context.Context, *ecs.DescribeTasksInput, ...func(*ecs.Options)) (*ecs.DescribeTasksOutput, error)
	UpdateService(context.Context, *ecs.UpdateServiceInput, ...func(*ecs.Options)) (*ecs.UpdateServiceOutput, error)
	DescribeServices(context.Context, *ecs.DescribeServicesInput, ...func(*ecs.Options)) (*ecs.DescribeServicesOutput, error)
}

type ec2API interface {
	DescribeSubnets(context.Context, *ec2.DescribeSubnetsInput, ...func(*ec2.Options)) (*ec2.DescribeSubnetsOutput, error)
	DescribeSecurityGroups(context.Context, *ec2.DescribeSecurityGroupsInput, ...func(*ec2.Options)) (*ec2.DescribeSecurityGroupsOutput, error)
}

type clients struct {
	ecr     ecrAPI
	ecs     ecsAPI
	ec2     ec2API
	account string
	region  string
}

func newClients(ctx context.Context) (*clients, error) {
	region := os.Getenv("AWS_REGION")
	if region == "" {
		return nil, errors.New("AWS_REGION is not set")
	}
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(region))
	if err != nil {
		return nil, err
	}
	id, err := sts.NewFromConfig(cfg).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return nil, err
	}
	return &clients{
		ecr:     ecr.NewFromConfig(cfg),
		ecs:     ecs.NewFromConfig(cfg),
		ec2:     ec2.NewFromConfig(cfg),
		account: aws.ToString(id.Account),
		region:  region,
	}, nil
}

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "cellctl:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: cellctl scan-check|deploy|ops-run|check-catalog|stacks [flags]")
	}
	switch args[0] {
	case "scan-check":
		return scanCheckCmd(ctx, args[1:])
	case "deploy":
		return deployCmd(ctx, args[1:])
	case "ops-run":
		return opsRunCmd(ctx, args[1:])
	case "check-catalog":
		return checkCatalogCmd(args[1:])
	case "stacks":
		return stacksCmd(args[1:])
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

// parseFlags parses args and fails if any flag in required is empty.
func parseFlags(fs *flag.FlagSet, args []string, required map[string]*string) error {
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	for name, v := range required {
		if *v == "" {
			return fmt.Errorf("--%s is required", name)
		}
	}
	return nil
}

// poll calls check every pollInterval until it reports done, fails, or ctx ends.
func poll(ctx context.Context, check func() (bool, error)) error {
	for {
		done, err := check()
		if err != nil || done {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pollInterval):
		}
	}
}

func scanCheckCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("scan-check", flag.ContinueOnError)
	env := fs.String("env", "", "environment")
	image := fs.String("image", "", "image name")
	tag := fs.String("tag", "", "image tag")
	timeout := fs.Duration("timeout", 10*time.Minute, "how long to wait for the scan")
	if err := parseFlags(fs, args, map[string]*string{"env": env, "image": image, "tag": tag}); err != nil {
		return err
	}
	c, err := newClients(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	repo := *env + "-" + *image
	var digest string
	err = poll(ctx, func() (bool, error) {
		var done bool
		var err error
		digest, done, err = checkScan(ctx, c.ecr, repo, *tag)
		// Right after a push, ECR may not have started the scan yet.
		if _, notStarted := errors.AsType[*ecrtypes.ScanNotFoundException](err); notStarted {
			return false, nil
		}
		return done, err
	})
	if err != nil {
		return fmt.Errorf("scan of %s:%s: %w", repo, *tag, err)
	}
	fmt.Println(digest)
	return nil
}
