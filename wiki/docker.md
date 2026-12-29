---
title: Docker
summary: Run Deriba in a Docker container, with your own configuration or with Prometheus.
section: Measurements
order: 13
---

Build the image in the folder that contains the source code, and start a container with the recorder, the background program that measures your connection:

```sh
docker build -t deriba .
docker run -d --name deriba --restart unless-stopped -v deriba:/home/deriba deriba
```

At the first start, the container creates a configuration in the volume `deriba`, where the recorder also stores the measurements. Run the other commands of Deriba inside the container:

```sh
docker exec deriba deriba status
docker exec -it deriba deriba show Cloudflare --last 3h
```

## Use your own configuration

Save your [configuration](configuration.md) as `deriba/config` in the current folder, and mount the folder `deriba` when you create the container:

```sh
docker run -d --name deriba --restart unless-stopped \
  -v deriba:/home/deriba \
  --mount "type=bind,source=$PWD/deriba,target=/home/deriba/.config/deriba,readonly" \
  deriba
```

After you have edited the file, load it with `docker exec deriba deriba reload`.

If the container already exists, remove it with `docker stop deriba` and `docker rm deriba` before you create the new one. The measurements remain in the volume.

## Prometheus

With the option `--metrics-address`, the recorder provides the results of the latest minute for Prometheus:

```sh
docker run -d --name deriba --restart unless-stopped \
  -v deriba:/home/deriba -p 127.0.0.1:9375:9375 \
  deriba deriba-entrypoint --metrics-address 0.0.0.0:9375
```

The address `127.0.0.1` in the option `-p` prevents access from other computers. See [Run the recorder](recorder.md#prometheus) for the configuration of Prometheus.

## Limitations

- Deriba cannot display desktop notifications from a container. To receive [alerts](alerts.md) as e-mails or push messages, add a mail program or `curl` to the image.
- The recorder cannot measure the routers along the path to a target, because it is not permitted to use raw sockets.
- On a Mac, the virtual machine of Colima may lose pings unless you start it with `colima start --network-address --network-preferred-route`.
