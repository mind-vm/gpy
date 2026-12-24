# An image with nothing but the gpy command: no distribution, no shell.
#   docker build -t gpy .
#   docker run --rm -i --network none --read-only --cap-drop ALL gpy run - < script.py
FROM golang:1.27 AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /gpy ./cmd/gpy

FROM scratch
COPY --from=build /gpy /gpy
USER 65534:65534
ENTRYPOINT ["/gpy"]
