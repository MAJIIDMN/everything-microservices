# The four programs of stage 3, one image for each. They share the build.
FROM golang:1.26.12-alpine@sha256:4d2cf55d41880773be5cf6ad35fbdd53d3555d44e476a7892594482eac973bbe AS build
WORKDIR /src
ENV CGO_ENABLED=0
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -trimpath -ldflags=-s -o /out/ ./cmd/market ./cmd/payments ./cmd/recommendations ./cmd/fakepay

# Alpine and not an empty image, because the health checks need its wget.
FROM alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e AS base
USER 65532:65532

FROM base AS market
COPY --from=build /out/market /market
ENTRYPOINT ["/market"]

FROM base AS payments
COPY --from=build /out/payments /payments
ENTRYPOINT ["/payments"]

FROM base AS recommendations
COPY --from=build /out/recommendations /recommendations
ENTRYPOINT ["/recommendations"]

FROM base AS fakepay
COPY --from=build /out/fakepay /fakepay
ENTRYPOINT ["/fakepay"]
