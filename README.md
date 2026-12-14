# gateway-go

[简体中文](README.zh-CN.md) · [在线文档](https://docs.iothub.cloud/gateway/index.html)

#### gateway-go is continuously running on the LAN to receive remote access requests for [OpenIoTHub](https://github.com/OpenIoTHub/OpenIoTHub) like frpc
###### Just run gateway-go,gateway-go showing a QR code, then use [OpenIoTHub](https://github.com/OpenIoTHub/OpenIoTHub) scan this QR code add this gateway-go, now you can access all network port and service from OpenIoTHub client

[![Get it from the Snap Store](https://snapcraft.io/static/images/badges/en/snap-store-white.svg)](https://snapcraft.io/gateway-go)

You can install the pre-compiled binary (in several different ways),
use Docker.

Here are the steps for each of them:
## NAS Install

#### [synology](https://www.synology.com)
Currently, you can [install it using Docker](https://www.bilibili.com/video/BV1of4y1G7Jb)
#### [CasaOS](https://www.casaos.io)、[ZimaOS](https://www.zimaspace.com)
Download directly from the app market [gateway-go](https://github.com/IceWhaleTech/CasaOS-AppStore/tree/main/Apps/Gateway-go)
#### [fnos](https://www.fnnas.com)
Currently, you can [install it using Docker](#running-with-docker)
#### [unRaid](https://unraid.net)
Currently, you can [install it using Docker](https://www.bilibili.com/video/BV1EzWFeSEGC)
#### [QNAP](https://www.qnap.com.cn/zh-cn)
Currently, you can [install it using Docker](#running-with-docker)
#### [ugnas](https://www.ugnas.com)
Currently, you can [install it using Docker](#running-with-docker)
#### [zspace](https://www.zspace.cn)
Currently, you can [install it using Docker](#running-with-docker)
## Router Install

#### [openwrt/entware/optware](https://openwrt.org/)
```sh
opkg update
opkg install gateway-go
```
#### use snapshot branch：https://downloads.openwrt.org/snapshots/ to get the latest version

## Install the pre-compiled binary

**homebrew** (may not be the latest version):

```sh
$ brew install gateway-go
```
homebrew pr [gateway-go](https://github.com/Homebrew/homebrew-core/blob/master/Formula/gateway-go.rb)
>config file :
>```text
> /usr/local/etc/gateway-go/gateway-go.yaml
>```


**snapcraft**:

```sh
$ sudo snap install gateway-go
```
>config file :
>```text
> /root/snap/gateway-go/current/gateway-go.yaml
>```

**scoop**:

```sh
$ scoop bucket add OpenIoTHub https://github.com/OpenIoTHub/scoop-bucket.git
$ scoop install gateway-go
```

**deb/rpm**:

Download the `.deb` or `.rpm` from the [releases page][releases] and
install with `dpkg -i` and `rpm -i` respectively.  
>config file :
>```text
> /etc/gateway-go/gateway-go.yaml
>```

**manually**:

Download the pre-compiled binaries from the [releases page][releases] and
copy to the desired location.

## Running with Docker

You can also use it within a Docker container. To do that, you'll need to
execute something more-or-less like the following, console will show a QR code for adding:

```sh
$ docker run -it --net=host openiothub/gateway-go:latest
```

Note that the image will almost always have the last stable Go version.

[releases]: https://github.com/OpenIoTHub/gateway-go/v2/releases
## Gateway info and optional capabilities

The access client can ask a gateway what it is and what it can do (`GetGatewayInfo`): program name and version,
operating system, hostname, uptime, and the list of capabilities this gateway currently provides. Clients use the
list to show or hide features. Gateways older than this request keep working with new clients, and old clients keep
working with new gateways; nothing in the configuration file is required.

Five capabilities go beyond port forwarding:

* `desktop` reports the remote-desktop services found on the gateway host (RDP on 3389, VNC on 5900), so the client
  can offer them without the user typing an address. Nothing is installed or started by the gateway.
* `files` lets the client browse, download and upload files in **one** directory of the gateway host. It is off
  until you name that directory, because everyone who holds an access token of this gateway can then read (and,
  unless `readonly` is set, change) what is in it.
* `datagram` gives the client a UDP socket on the gateway host: it sends and receives whole datagrams to and from
  any number of LAN devices through one stream. Protocols that need this (Matter, CoAP, vendor protocols) can then be
  spoken by the client itself. The client may ask for a fixed local port, for devices that answer to a well-known
  port instead of the sender (Govee, WiZ); only one stream can hold a given port at a time.
* `matter` browses the gateway's network for Matter devices (DNS-SD types `_matterc._udp` and `_matter._tcp`) and
  reports what they advertise. The gateway takes no part in commissioning or control and stores no Matter
  credentials: the client is the Matter controller and reaches the devices through `datagram`, so it needs both.
* `ble` lends the gateway's Bluetooth controller to the client (Linux with BlueZ only, listed only while a powered
  controller is present): advertisements are forwarded as they are received, and the client opens GATT connections,
  reads, writes and subscribes through one stream. The gateway does not pair and stores no Bluetooth keys. The user
  running the gateway must be allowed to use BlueZ on the system D-Bus (usually the `bluetooth` group). Raw
  advertisement bytes need `CAP_NET_ADMIN` (for example `AmbientCapabilities=CAP_NET_ADMIN` in the systemd unit, or
  root with `--net=host` in Docker), and the capability then reports `raw: true`; without it the gateway rebuilds
  them from what BlueZ has parsed.

The `serial` capability also lists the serial ports of the gateway host with their USB vendor and product ids
(`serialList`), so the client can recognise Zigbee and Z-Wave sticks instead of asking for a port name.

These, and any other non-core capability, can be switched off per gateway. All keys are optional; add them to
`gateway-go.yaml` only when needed:

```yaml
capabilities:
    # ids: stcp udp ws ssh serial mdns portscan sysstatus ipv6 multicast tap tun p2p files desktop datagram matter ble
    disabled: [ssh, tap, tun]
    files:
        root: /srv/share
        readonly: false
```

A disabled capability is not advertised, and requests for it are refused the same way an unknown request is.
To leave the code out of the binary altogether, build with `-tags nofiles,nodesktop,nodatagram,nomatter,noble`.

## Gateway info and optional capabilities

The access client can ask a gateway what it is and what it can do (`GetGatewayInfo`): program name and version,
operating system, hostname, uptime, and the list of capabilities this gateway currently provides. Clients use the
list to show or hide features. Gateways older than this request keep working with new clients, and old clients keep
working with new gateways; nothing in the configuration file is required.

Five capabilities go beyond port forwarding:

* `desktop` reports the remote-desktop services found on the gateway host (RDP on 3389, VNC on 5900), so the client
  can offer them without the user typing an address. Nothing is installed or started by the gateway.
* `files` lets the client browse, download and upload files in **one** directory of the gateway host. It is off
  until you name that directory, because everyone who holds an access token of this gateway can then read (and,
  unless `readonly` is set, change) what is in it.
* `datagram` gives the client a UDP socket on the gateway host: it sends and receives whole datagrams to and from
  any number of LAN devices through one stream. Protocols that need this (Matter, CoAP, vendor protocols) can then be
  spoken by the client itself. The client may ask for a fixed local port, for devices that answer to a well-known
  port instead of the sender (Govee, WiZ); only one stream can hold a given port at a time.
* `matter` browses the gateway's network for Matter devices (DNS-SD types `_matterc._udp` and `_matter._tcp`) and
  reports what they advertise. The gateway takes no part in commissioning or control and stores no Matter
  credentials: the client is the Matter controller and reaches the devices through `datagram`, so it needs both.
* `ble` lends the gateway's Bluetooth controller to the client (Linux with BlueZ only, listed only while a powered
  controller is present): advertisements are forwarded as they are received, and the client opens GATT connections,
  reads, writes and subscribes through one stream. The gateway does not pair and stores no Bluetooth keys. The user
  running the gateway must be allowed to use BlueZ on the system D-Bus (usually the `bluetooth` group). Raw
  advertisement bytes need `CAP_NET_ADMIN` (for example `AmbientCapabilities=CAP_NET_ADMIN` in the systemd unit, or
  root with `--net=host` in Docker), and the capability then reports `raw: true`; without it the gateway rebuilds
  them from what BlueZ has parsed.

The `serial` capability also lists the serial ports of the gateway host with their USB vendor and product ids
(`serialList`), so the client can recognise Zigbee and Z-Wave sticks instead of asking for a port name.

These, and any other non-core capability, can be switched off per gateway. All keys are optional; add them to
`gateway-go.yaml` only when needed:

```yaml
capabilities:
    # ids: stcp udp ws ssh serial mdns portscan sysstatus ipv6 multicast tap tun p2p files desktop datagram matter ble
    disabled: [ssh, tap, tun]
    files:
        root: /srv/share
        readonly: false
```

A disabled capability is not advertised, and requests for it are refused the same way an unknown request is.
To leave the code out of the binary altogether, build with `-tags nofiles,nodesktop,nodatagram,nomatter,noble`.

## Access log

The gateway page (`http://<gateway>:34323/`) lists what access clients recently asked this gateway to do: the type of
each request (`tcp`, `udp`, `ssh`, `ws`, `service`, ...), its target (`host:port`, URL, service name) and whether the
gateway reached it. The same data is available as JSON from `GET /api/access-log[?limit=N]`.

Only the latest 200 entries are kept, in memory, with bounded string lengths; repeated identical requests are merged
into one entry with a counter. Nothing is written to disk and the list is empty again after a restart. Credentials
(SSH user and password, the user-info and query string of URLs) are never recorded.

## Build dynamic/static Library
```shell
#build and push mobile lib
#install gomobile(at system cli)
go install golang.org/x/mobile/cmd/gobind@latest
go install golang.org/x/mobile/cmd/gomobile@latest
gomobile init
gomobile version
go get -u golang.org/x/mobile/...
#
export GO111MODULE="off"
gomobile bind -target=android  -o gateway.aar
gomobile bind -ldflags '-w -s -extldflags "-lresolve"' --target=ios,macos,iossimulator -o OpenIoTHubGateway.xcframework ./client
#
#https://gitee.com/OpenIoThub/mobile-lib-podspec
#git tag -a 0.0.1 -m '0.0.1'
#git pus --tags
#pod trunk push ./OpenIoTHubGateway.podspec --skip-import-validation --allow-warnings
#
mvn gpg:sign-and-deploy-file -DrepositoryId=ossrh -Dfile=gateway.aar -DpomFile=gateway.pom -Durl=https://s01.oss.sonatype.org/service/local/staging/deploy/maven2/
mvn deploy:deploy-file -Dfile=client.aar -DgroupId=cloud.iothub -DartifactId=gateway -Dversion=0.0.1 -Dpackaging=aar -DrepositoryId=github -Durl=https://maven.pkg.github.com/OpenIoTHub/gateway-go/v2
```
```shell
#for build windows dll
echo "building windows dll"
#brew install mingw-w64
#sudo apt-get install binutils-mingw-w64
# shellcheck disable=SC2034
export CGO_ENABLED=1
export CC=x86_64-w64-mingw32-gcc
export CXX=x86_64-w64-mingw32-g++
export GOOS=windows GOARCH=amd64
go build -tags windows -ldflags=-w -trimpath -o ./build/windows/gateway_amd64.dll -buildmode=c-shared main.go
```
```shell
#for build linux/android so file
echo "building linux/android so file"
# Linux and Android share this dynamic library
export CGO_ENABLED=1
export GOARCH=amd64
export GOOS=linux
go build -tags linux -ldflags=-w -trimpath -o build/linux/libgateway_amd64.so -buildmode c-shared main.go
# shellcheck disable=SC2034
export CGO_ENABLED=1
export GOARCH=arm64
export GOOS=linux
#sudo apt install gcc-aarch64-linux-gnu
export CC=aarch64-linux-gnu-gcc
##sudo apt install g++-aarch64-linux-gnu
#export CXX=aarch64-linux-gnu-g++
##sudo apt-get install binutils-aarch64-linux-gnu
#export AR=aarch64-linux-gnu-ar
go build -tags linux -ldflags=-w -trimpath -o build/linux/libgateway_arm64.so -buildmode c-shared main.go
```