# Your own settings for the SAM targets: copy env.mk.example to env-local.mk (gitignored) and fill it in.
-include env-local.mk
.PHONY: mac linux clean snapshot lambda check-env sam-package sam-deploy sam-remove

mac:
	env GOOS=darwin GOARCH=amd64 go build -o connect-backup cmd/main.go

linux:
	env GOOS=linux GOARCH=amd64 go build -o connect-backup.linux cmd/main.go
	zip -qu9 lexbelt.linux.zip ./lexbelt.linux

# connect-backup-lambda is the binary the old make lambda built, before bootstrap
clean:
	rm -f connect-backup.linux connect-backup.linux.gz connect-backup bootstrap connect-backup-lambda.zip connect-backup-lambda
	rm -rf dist/

# A local release build into dist/, nothing published. Releases are made with Actions → Release → Run workflow on
# master (CONTRIBUTING.md).
snapshot:
	goreleaser release --snapshot --clean --skip=publish

# The Lambda runs on the OS-only runtime provided.al2023 on arm64 (lambda/template.yaml), which runs the zip's binary
# named bootstrap; lambda.norpc leaves out the RPC mode only the retired go1.x runtime used
lambda:
	env GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -tags lambda.norpc -trimpath -o bootstrap ./lambda
	rm -f connect-backup-lambda.zip
	zip -q9 connect-backup-lambda.zip bootstrap

# Settings the SAM targets need: check-env refuses any left empty. CONNECT-INSTANCE-ID may be empty (every instance)
REQUIRED-ENV := STACK-NAME BUILD-PROFILE DEPLOY-PROFILE REGION SAM-BUCKET BACKUP-BUCKET

check-env:
	@test -f env-local.mk || { echo "env-local.mk is missing: cp env.mk.example env-local.mk, then fill in your values" >&2; exit 1; }
	@! grep -q -E '=(your-|00000000-)' env-local.mk || { echo "env-local.mk still has placeholder values from env.mk.example: fill in your own" >&2; exit 1; }
	@for v in $(foreach v,$(REQUIRED-ENV),$(v)=$(if $(strip $($(v))),set)); do \
		case $$v in *=) echo "$${v%=} is empty or missing in env-local.mk: set it (only CONNECT-INSTANCE-ID may be empty)" >&2; exit 1;; esac; \
	done

sam-package: check-env
	sam package --profile $(BUILD-PROFILE) --region $(REGION) --template-file lambda/template.yaml --s3-bucket $(SAM-BUCKET) \
	--output-template-file packaged.yaml

# Quoted twice: the shell takes the ' and SAM the ". SAM drops an empty value without them, and the stack keeps its old one
sam-deploy: sam-package
	sam deploy --profile $(DEPLOY-PROFILE) --region $(REGION) --template-file packaged.yaml --stack-name $(STACK-NAME) --capabilities CAPABILITY_IAM \
	--parameter-overrides ParameterKey=connectInstanceId,ParameterValue='"$(CONNECT-INSTANCE-ID)"' \
	ParameterKey=bucketName,ParameterValue='"$(BACKUP-BUCKET)"' $(EXTRA-PARAMETERS)

sam-remove: check-env
	aws --profile $(DEPLOY-PROFILE) --region $(REGION) cloudformation delete-stack  --stack-name $(STACK-NAME)
	aws --profile $(DEPLOY-PROFILE) --region $(REGION) cloudformation wait stack-delete-complete --stack-name $(STACK-NAME)

