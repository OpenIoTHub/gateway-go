package services

import (
	"strconv"

	"github.com/OpenIoTHub/gateway-go/v2/accesslog"
	"github.com/OpenIoTHub/gateway-go/v2/utils/qr"
	"github.com/gin-gonic/gin"
	"github.com/skip2/go-qrcode"
)

func (gm *GatewayCtl) IndexHandler(c *gin.Context) {
	htmlContent := `
<!DOCTYPE html>
<html lang="zh">
<head>
    <meta charset="UTF-8">
	<title>OpenIoThub gateway-go - NAT tool for remote control</title>
    <style>
        body {
            display: flex;
            flex-direction: column;
            justify-content: center;
            align-items: center;
            min-height: 100vh;
            margin: 0;
        }
        img {
            max-width: 100%;
            height: auto;
            margin-bottom: 20px;
        }
        .tip {
            color: green;
            text-align: center;
            font-size: 1.2em;
        }
        #access-log {
            width: min(960px, 96vw);
            margin: 32px 0 24px;
            font-family: system-ui, sans-serif;
        }
        #access-log h2 { font-size: 1.1em; margin: 0 0 8px; }
        #access-log table { width: 100%; border-collapse: collapse; font-size: 0.9em; }
        #access-log th, #access-log td {
            text-align: left;
            padding: 6px 8px;
            border-bottom: 1px solid #ddd;
            vertical-align: top;
        }
        #access-log th, #access-log td.nowrap { white-space: nowrap; }
        #access-log td.target { font-family: ui-monospace, monospace; word-break: break-all; }
        #access-log .ok { color: green; }
        #access-log .failed { color: #c0392b; }
        #access-log .empty { color: #888; padding: 12px 0; }
    </style>
</head>
<body>
    <img src="/DisplayQrHandler" alt="扫码添加二维码">
    <div class="tip">使用<a href="https://m.malink.cn/s/RNzqia">云亿连</a>(从应用市场搜索下载或拷贝本链接在移动端打开)扫描上述二维码添加本网关，然后添加主机，主机下面添加端口就可以访问目标端口了！<a href="https://www.bilibili.com/video/BV1Tw9pYJE4B">视频教程🌐</a><a href="https://docs.iothub.cloud/typical/index.html#casaoszimaos">文档🌐</a><a href="https://github.com/OpenIoTHub/gateway-go">开源地址🌐</a></div>
    <div class="tip">Use <a href="https://github.com/OpenIoTHub/OpenIoTHub">OpenIoTHub</a> to scan the above QR code and add a gateway,then add host,add host's port,finally, enjoy remote control.<a href="https://github.com/OpenIoTHub/gateway-go">HomePage🌐</a></div>
    <div id="access-log">
        <h2>访问日志 / Access log</h2>
        <table>
            <thead><tr><th>时间 / Time</th><th>类型 / Type</th><th>目标 / Target</th><th>结果 / Result</th><th>次数 / Count</th></tr></thead>
            <tbody id="access-log-rows"></tbody>
        </table>
        <div class="empty" id="access-log-empty">暂无访问记录 / No access yet</div>
    </div>
    <script>
        (function () {
            var rows = document.getElementById('access-log-rows');
            var empty = document.getElementById('access-log-empty');
            function pad(n) { return n < 10 ? '0' + n : '' + n; }
            function when(seconds) {
                var d = new Date(seconds * 1000);
                return d.getFullYear() + '-' + pad(d.getMonth() + 1) + '-' + pad(d.getDate()) + ' ' +
                    pad(d.getHours()) + ':' + pad(d.getMinutes()) + ':' + pad(d.getSeconds());
            }
            // 目标和原因来自访问端：一律当作纯文本（textContent），不能拼进 HTML
            function cell(row, text, cls) {
                var td = document.createElement('td');
                td.textContent = text;
                if (cls) td.className = cls;
                row.appendChild(td);
            }
            function render(entries) {
                rows.textContent = '';
                entries.forEach(function (e) {
                    var tr = document.createElement('tr');
                    cell(tr, when(e.time), 'nowrap');
                    cell(tr, String(e.type), 'nowrap');
                    cell(tr, String(e.target), 'target');
                    cell(tr, e.ok ? 'OK' : String(e.error || 'failed'), e.ok ? 'ok' : 'failed');
                    cell(tr, String(e.count));
                    rows.appendChild(tr);
                });
                empty.style.display = entries.length ? 'none' : '';
            }
            function load() {
                fetch('/api/access-log?limit=50', { cache: 'no-store' })
                    .then(function (r) { return r.json(); })
                    .then(function (data) { render(Array.isArray(data.entries) ? data.entries : []); })
                    .catch(function () {});
            }
            load();
            setInterval(load, 5000);
        })();
    </script>
</body>
</html>
`
	c.Data(200, "text/html", []byte(htmlContent))
}

// AccessLogHandler 返回最近的访问记录（PROTOCOL §12.1）：从新到旧，?limit=N 限制条数。
func (gm *GatewayCtl) AccessLogHandler(c *gin.Context) {
	limit, err := strconv.Atoi(c.Query("limit"))
	if err != nil || limit < 0 {
		limit = 0
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(200, gin.H{
		"capacity": accesslog.Default.Capacity(),
		"entries":  accesslog.Default.Snapshot(limit),
	})
}

func (gm *GatewayCtl) DisplayQrHandler(c *gin.Context) {
	if !gm.Loged() {
		c.Data(200, "text/plain", []byte("no gateway login"))
		return
	}
	gatewayUUID, serverHost, err := gm.GetLoginInfo()
	if err != nil {
		c.Data(200, "text/plain", []byte(err.Error()))
		return
	}

	var qrCode *qrcode.QRCode
	if serverHost == "" || serverHost == qr.STDHost {
		qrCode, err = qr.GetQrById(gatewayUUID)
	} else {
		qrCode, err = qr.GetQrByIdAndHost(gatewayUUID, serverHost)
	}
	if err != nil {
		c.Data(200, "text/plain", []byte(err.Error()))
		return
	}
	png, err := qrCode.PNG(300)
	if err != nil {
		c.Data(200, "text/plain", []byte(err.Error()))
		return
	}
	// 登录的服务器可能变化，二维码不要被浏览器缓存
	c.Header("Cache-Control", "no-store")
	c.Data(200, "image/png", png)
}
