FROM golang:1.25.5-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /inference-o11y-lab ./cmd/inference-o11y-lab

FROM alpine:3.23.0
RUN apk add --no-cache ca-certificates && \
    addgroup -g 65532 app && adduser -D -u 65532 -G app app && \
    mkdir /results && chown app:app /results
COPY --from=build /inference-o11y-lab /usr/local/bin/inference-o11y-lab
USER 65532:65532
ENTRYPOINT ["inference-o11y-lab"]
CMD ["agent"]
