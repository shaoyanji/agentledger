# syntax=docker/dockerfile:1
# Multi-stage build of the hosted service. Final image: distroless static,
# non-root, ~50 MB (most of it the Hedera SDK).
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY cloud/go.mod cloud/go.sum ./cloud/
RUN cd cloud && go mod download
COPY . .
RUN cd cloud && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/agentledger-cloud ./cmd/agentledger-cloud \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/agentledger ../cmd/agentledger

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/agentledger-cloud /out/agentledger /usr/local/bin/
COPY cloud/config/plans.example.json /etc/agentledger/plans.json
ENV AGENTLEDGER_ADDR=:8080 AGENTLEDGER_PLANS_FILE=/etc/agentledger/plans.json
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/usr/local/bin/agentledger-cloud"]
CMD ["serve"]
