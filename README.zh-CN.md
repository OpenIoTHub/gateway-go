# gateway-go

[English](README.md) · [在线文档](https://docs.iothub.cloud/gateway/index.html)

#### gateway-go 持续运行在局域网里，像 frpc 一样接收发往 [OpenIoTHub](https://github.com/OpenIoTHub/OpenIoTHub) 的远程访问请求

###### 运行 gateway-go，它会显示一个二维码。用 [OpenIoTHub](https://github.com/OpenIoTHub/OpenIoTHub) 扫这个二维码添加这台 gateway-go，之后就可以从 OpenIoTHub 客户端访问该网络上的端口和服务

[![Get it from the Snap Store](https://snapcraft.io/static/images/badges/en/snap-store-white.svg)](https://snapcraft.io/gateway-go)

可以用多种方式安装预编译二进制，也可以使用 Docker。

各种方式的步骤如下：

## 在 NAS 上安装

#### [synology](https://www.synology.com)
目前可以 [用 Docker 安装](https://www.bilibili.com/video/BV1of4y1G7Jb)
#### [CasaOS](https://www.casaos.io)、[ZimaOS](https://www.zimaspace.com)
直接从应用市场下载 [gateway-go](https://github.com/IceWhaleTech/CasaOS-AppStore/tree/main/Apps/Gateway-go)
#### [fnos](https://www.fnnas.com)
目前可以 [用 Docker 安装](#使用-docker-运行)
#### [unRaid](https://unraid.net)
目前可以 [用 Docker 安装](https://www.bilibili.com/video/BV1EzWFeSEGC)
#### [QNAP](https://www.qnap.com.cn/zh-cn)
目前可以 [用 Docker 安装](#使用-docker-运行)
#### [ugnas](https://www.ugnas.com)
目前可以 [用 Docker 安装](#使用-docker-运行)
#### [zspace](https://www.zspace.cn)
目前可以 [用 Docker 安装](#使用-docker-运行)
## 在路由器上安装

#### [openwrt/entware/optware](https://openwrt.org/)
```sh
opkg update
opkg install gateway-go
```
#### 使用 snapshot 分支获取最新版本：https://downloads.openwrt.org/snapshots/

## 安装预编译二进制

**homebrew**（未必是最新版本）：

```sh
$ brew install gateway-go
```
homebrew 配方 [gateway-go](https://github.com/Homebrew/homebrew-core/blob/master/Formula/gateway-go.rb)
>配置文件：
>```text
> /usr/local/etc/gateway-go/gateway-go.yaml
>```


**snapcraft**：

```sh
$ sudo snap install gateway-go
```
>配置文件：
>```text
> /root/snap/gateway-go/current/gateway-go.yaml
>```

**scoop**：

```sh
$ scoop bucket add OpenIoTHub https://github.com/OpenIoTHub/scoop-bucket.git
$ scoop install gateway-go
```

**deb/rpm**：

从 [发布页][releases] 下载 `.deb` 或 `.rpm`，分别用 `dpkg -i` 和 `rpm -i` 安装。
>配置文件：
>```text
> /etc/gateway-go/gateway-go.yaml
>```

**手动安装**：

从 [发布页][releases] 下载预编译二进制，复制到需要的位置。

## 使用 Docker 运行

也可以在 Docker 容器里运行。大致执行下面的命令，控制台会显示用于添加网关的二维码：

```sh
$ docker run -it --net=host openiothub/gateway-go:latest
```

该镜像几乎总是带有最新的稳定版 Go。

[releases]: https://github.com/OpenIoTHub/gateway-go/v2/releases
## 网关信息与可选能力

访问端可以询问网关它是什么、能做什么（`GetGatewayInfo`）：程序名与版本、操作系统、主机名、运行时间，以及这台网关当前提供的能力列表。客户端用这份列表决定显示或隐藏功能。比该请求更旧的网关仍能配合新客户端，旧客户端也能配合新网关；配置文件里不必为此增加任何内容。

有五项能力超出端口转发：

* `desktop` 报告网关主机上发现的远程桌面服务（3389 端口的 RDP、5900 端口的 VNC），客户端不必让用户手填地址就能提供入口。网关不会安装或启动这些服务。
* `files` 让客户端浏览、下载和上传网关主机上**一个**目录中的文件。写明该目录之前这项能力是关闭的，因为持有这台网关访问令牌的人随后都能读取其中的内容（除非设置了 `readonly`，否则还能修改）。
* `datagram` 把网关主机上的一个 UDP 套接字交给客户端：经一条流，向任意多台局域网设备发送和接收完整数据报。需要这种方式的协议（Matter、CoAP、厂商协议）就可以由客户端自己来讲。客户端可以要求固定的本地端口，用于那些回复到知名端口、而不是回复给发送方的设备（Govee、WiZ）；同一时间只有一条流能占用给定端口。
* `matter` 在网关所在网络中浏览 Matter 设备（DNS-SD 类型 `_matterc._udp` 和 `_matter._tcp`），并报告它们广播的内容。网关不参与配网或控制，也不保存任何 Matter 凭据：客户端才是 Matter 控制器，并通过 `datagram` 到达设备，因此两者都需要。
* `ble` 把网关的蓝牙控制器借给客户端（仅限带 BlueZ 的 Linux，并且只有存在已开启的控制器时才会列出）：广告按收到的原样转发，客户端经一条流建立 GATT 连接，并进行读取、写入和订阅。网关不配对，也不保存蓝牙密钥。运行网关的用户必须被允许使用系统 D-Bus 上的 BlueZ（通常是 `bluetooth` 组）。原始广告字节需要 `CAP_NET_ADMIN`（例如在 systemd 单元中设置 `AmbientCapabilities=CAP_NET_ADMIN`，或在 Docker 中以 root 加上 `--net=host`），此时该能力会报告 `raw: true`；没有该权限时，网关根据 BlueZ 已经解析出的内容重新组装广告。

`serial` 能力还会列出网关主机上的串口及其 USB 厂商号和产品号（`serialList`），这样客户端就能识别 Zigbee 和 Z-Wave 适配器，而不必询问端口名。

这些能力以及其他非核心能力都可以按网关单独关闭。所有键都是可选的；只在需要时写进 `gateway-go.yaml`：

```yaml
capabilities:
    # ids: stcp udp ws ssh serial mdns portscan sysstatus ipv6 multicast tap tun p2p files desktop datagram matter ble
    disabled: [ssh, tap, tun]
    files:
        root: /srv/share
        readonly: false
```

被关闭的能力不会对外宣告，对它的请求会像未知请求一样被拒绝。
若要彻底不把相应代码编进二进制，请使用 `-tags nofiles,nodesktop,nodatagram,nomatter,noble` 构建。

## 访问日志

网关页面（`http://<gateway>:34323/`）列出访问端最近要求这台网关做的事：每条请求的类型（`tcp`、`udp`、`ssh`、`ws`、`service` 等）、目标（`host:port`、URL、服务名），以及网关是否连上了该目标。同一份数据也可以用 JSON 从 `GET /api/access-log[?limit=N]` 取得。

只在内存中保留最近 200 条，字符串长度有上限；重复的相同请求会合并成一条并带计数。内容不写入磁盘，重启后列表为空。凭据（SSH 用户名和密码、URL 的用户信息与查询字符串）不会被记录。

## 构建动态库 / 静态库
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
# Linux 和 Android 共用这份动态库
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
