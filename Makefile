CLUSTER ?= url-shortener
IMAGE   ?= url-shortener-api:dev
K3S     := floci-aws-eks-$(CLUSTER)

# aws CLI via Docker: avoids host install issues. Override with AWS=aws to use a local one.
AWS ?= docker run --rm -e AWS_ENDPOINT_URL=http://host.docker.internal:4566 \
	-e AWS_DEFAULT_REGION=us-east-1 -e AWS_ACCESS_KEY_ID=test -e AWS_SECRET_ACCESS_KEY=test \
	-e AWS_PAGER= amazon/aws-cli

.PHONY: run test openapi build up cluster deploy kubeconfig forward down

# Runs the production image with the same hardening as k8s/api.yaml.
# curl localhost:8080 -> API, curl localhost:9090/healthz -> probe port. Ctrl-C stops it.
run: build
	docker run --rm --name url-shortener-api --read-only --cap-drop ALL \
		--security-opt no-new-privileges:true \
		-p 127.0.0.1:8080:8080 -p 127.0.0.1:9090:9090 $(IMAGE)

# Tests run inside the Dockerfile `test` stage (offline). --no-cache-filter forces a real run.
test:
	docker build --target test --no-cache-filter test --progress=plain .

# Rewrite api/openapi.yaml from the handlers, then check it.
openapi:
	UPDATE_OPENAPI=1 go test ./cmd/api -count=1 -run TestOpenAPIDocumentMatchesTheHandlers

build:
	docker build --build-arg REVISION=$$(git rev-parse HEAD) -t $(IMAGE) .

# Local AWS (floci)
up:
	docker compose up -d
	@until curl -sf -o /dev/null localhost:4566/_floci/ui; do sleep 1; done

# EKS cluster (real k3s container) inside floci. Idempotent.
cluster: up
	@out=$$($(AWS) iam create-role --role-name eks-role --assume-role-policy-document \
	  '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"eks.amazonaws.com"},"Action":"sts:AssumeRole"}]}' 2>&1) \
	  || echo "$$out" | grep -q EntityAlreadyExists || { echo "$$out" >&2; exit 1; }
	@out=$$($(AWS) eks create-cluster --name $(CLUSTER) --role-arn arn:aws:iam::000000000000:role/eks-role \
	  --resources-vpc-config subnetIds=subnet-default-us-east-1-a,subnet-default-us-east-1-b 2>&1) \
	  || echo "$$out" | grep -q ResourceInUseException || { echo "$$out" >&2; exit 1; }
	@until [ "$$($(AWS) eks describe-cluster --name $(CLUSTER) --query cluster.status --output text)" = ACTIVE ]; do sleep 3; done
	@echo "cluster $(CLUSTER) ACTIVE"

# Load image into the cluster node and apply manifests.
deploy: build
	docker save $(IMAGE) | docker exec -i $(K3S) ctr images import -
	docker exec -i $(K3S) kubectl apply -f - < k8s/api.yaml
	docker exec $(K3S) kubectl rollout restart deploy/api
	docker exec $(K3S) kubectl rollout status deploy/api --timeout=120s

# kubeconfig for host kubectl (k3s API is published on host port 6500).
kubeconfig:
	docker exec $(K3S) cat /etc/rancher/k3s/k3s.yaml | sed 's#https://127.0.0.1:6443#https://127.0.0.1:6500#' > .kubeconfig
	@chmod 600 .kubeconfig

# curl localhost:8080 -> API, curl localhost:9090/healthz -> probe port.
forward: kubeconfig
	kubectl --kubeconfig .kubeconfig port-forward deploy/api 8080:8080 9090:9090

# Stops everything. Floci state stays in ./.floci-data (delete it by hand for a clean slate).
down:
	-docker rm -f $(K3S) floci-aws-ecr-registry floci-aws-ui
	docker compose down
