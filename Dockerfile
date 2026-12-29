# The daemon runs in the foreground, so `docker logs` shows its log. The volume at /home/deriba contains the
# configuration, the data and the state. See wiki/docker.md.

FROM golang:1.27-alpine AS go
ARG VERSION=0.9.0-dev
WORKDIR /src/go
COPY go/ .
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o /out/deriba ./cmd/deriba

# The daemon is compiled to a native executable, which requires the C library of this image or a newer one. Ubuntu
# 24.04 (noble) has an older one than the final image.
FROM mcr.microsoft.com/dotnet/sdk:10.0-noble-aot AS daemon
ARG VERSION=0.9.0-dev
WORKDIR /src/csharp
COPY csharp/ .
RUN dotnet publish src/Deribad.csproj --configuration Release --output /out/bin -p:DeribaVersion="$VERSION"

FROM debian:trixie-slim
# The Curl probe requires the CA certificates for HTTPS.
RUN apt-get update \
	&& apt-get install --yes --no-install-recommends ca-certificates \
	&& rm -rf /var/lib/apt/lists/*
# Deriba expects the daemon in PREFIX/lib/deriba/deribad, as after make install.
COPY --from=go /out/deriba /usr/local/bin/deriba
COPY --from=daemon /out /usr/local/lib/deriba/deribad
COPY contrib/docker/entrypoint.sh /usr/local/bin/deriba-entrypoint
RUN useradd --create-home deriba
USER deriba
VOLUME /home/deriba
CMD ["deriba-entrypoint"]
