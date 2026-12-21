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
<!-- en, zh, zh-Hant, ja, ko. Follows the browser language; anything else is English. -->
<html lang="en">
<head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1">
    <title>OpenIoTHub gateway-go</title>
    <style>
        body {
            display: flex;
            flex-direction: column;
            justify-content: center;
            align-items: center;
            min-height: 100vh;
            margin: 0;
            font-family: system-ui, sans-serif;
        }
        .bar {
            align-self: flex-end;
            margin: 12px 16px 0 0;
            font-size: 0.9em;
        }
        .bar label { margin-right: 6px; }
        .qr-box {
            display: flex;
            flex-direction: column;
            align-items: center;
            margin: 16px 0 20px;
            padding: 16px 20px;
            border: 1px solid #f0c36d;
            background: #fffaf0;
            border-radius: 10px;
            max-width: min(420px, 92vw);
            text-align: center;
        }
        .qr-warn {
            color: #b45309;
            font-size: 0.92em;
            line-height: 1.5;
            margin: 0 0 12px;
        }
        .qr-toggle {
            padding: 8px 18px;
            font-size: 0.95em;
            border-radius: 8px;
            border: 0;
            background: #07c160;
            color: #fff;
            cursor: pointer;
        }
        .qr-toggle:hover { opacity: 0.9; }
        [hidden] { display: none !important; }
        img {
            max-width: 100%;
            height: auto;
            margin: 14px 0 4px;
        }
        .tip {
            color: green;
            text-align: center;
            font-size: 1.2em;
            max-width: 960px;
            padding: 0 16px;
        }
        #access-log {
            width: min(960px, 96vw);
            margin: 32px 0 24px;
        }
        #access-log h2 { font-size: 1.1em; margin: 0 0 8px; text-align: center; }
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
        #access-log .empty { color: #888; padding: 12px 0; text-align: center; }
    </style>
</head>
<body>
    <div class="bar">
        <label id="lang-label" for="lang">Language</label>
        <select id="lang"></select>
    </div>
    <div class="qr-box">
        <div id="qr-warn" class="qr-warn">Keep this QR code private. Do not screenshot or share it with others, or unauthorized users may access your gateway.</div>
        <button id="qr-toggle" class="qr-toggle" type="button">Show QR code</button>
        <img id="qr" data-src="/DisplayQrHandler" alt="QR code to add this gateway" hidden>
    </div>
    <div id="tip" class="tip">Use <a href="https://m.malink.cn/s/RNzqia" rel="noopener">云亿连</a> (install it from an app store, or open this link on a phone) to scan the QR code above and add this gateway. Then add a host, and add a port under that host, to reach the target. <a href="https://www.bilibili.com/video/BV1Tw9pYJE4B" rel="noopener">Video</a> <a href="https://docs.iothub.cloud/typical/index.html#casaoszimaos" rel="noopener">Docs</a> <a id="source-link" href="https://github.com/OpenIoTHub/gateway-go" rel="noopener">Source</a></div>
    <div id="access-log">
        <h2 id="log-title">Access log</h2>
        <table id="access-log-table" hidden>
            <thead>
                <tr>
                    <th id="col-time">Time</th>
                    <th id="col-type">Type</th>
                    <th id="col-target">Target</th>
                    <th id="col-result">Result</th>
                    <th id="col-count">Count</th>
                </tr>
            </thead>
            <tbody id="access-log-body"></tbody>
        </table>
        <div class="empty" id="access-log-empty">No access yet</div>
    </div>
    <script>
    (function () {
        // 英语、简体中文、繁体中文、日语、韩语。跟随 navigator.languages；都对不上用英语。
        // 右上角的选择记在 localStorage，默认「跟随系统」。文案只用 textContent 写入。
        var SOURCE = "https://github.com/OpenIoTHub/gateway-go";
        var PRODUCT = "gateway-go";
        var LANG_KEY = "oih-gw-lang";
        var PACKS = {
            en: {
                htmlLang: "en",
                name: "English",
                langLabel: "Language",
                langAuto: "System language",
                docTitle: "OpenIoTHub {product}",
                qrAlt: "QR code to add this gateway",
                qrWarn: "Keep this QR code private. Do not screenshot or share it with others, or unauthorized users may access your gateway.",
                qrShow: "Show QR code",
                qrHide: "Hide QR code",
                tipLead: "Use ",
                appName: "云亿连",
                tipMid: " (install it from an app store, or open this link on a phone) to scan the QR code above and add this gateway. Then add a host, and add a port under that host, to reach the target. ",
                video: "Video",
                docs: "Docs",
                source: "Source",
                logTitle: "Access log",
                time: "Time",
                type: "Type",
                target: "Target",
                result: "Result",
                count: "Count",
                empty: "No access yet",
                ok: "OK",
                failed: "Failed"
            },
            zh: {
                htmlLang: "zh-CN",
                name: "简体中文",
                langLabel: "语言",
                langAuto: "跟随系统",
                docTitle: "OpenIoTHub 网关 {product}",
                qrAlt: "扫码添加本网关的二维码",
                qrWarn: "请勿将此二维码截图或泄露给他人，以免他人添加或访问您的网关。",
                qrShow: "点击显示二维码",
                qrHide: "隐藏二维码",
                tipLead: "使用",
                appName: "云亿连",
                tipMid: "（在应用市场搜索下载，或在手机上打开此链接）扫描上面的二维码添加本网关，然后添加主机，在主机下添加端口，就可以访问目标端口了。",
                video: "视频教程",
                docs: "文档",
                source: "开源地址",
                logTitle: "访问日志",
                time: "时间",
                type: "类型",
                target: "目标",
                result: "结果",
                count: "次数",
                empty: "暂无访问记录",
                ok: "成功",
                failed: "失败"
            },
            "zh-Hant": {
                htmlLang: "zh-Hant",
                name: "繁體中文",
                langLabel: "語言",
                langAuto: "跟隨系統",
                docTitle: "OpenIoTHub 閘道 {product}",
                qrAlt: "掃碼加入此閘道的 QR code",
                qrWarn: "請勿將此 QR code 截圖或洩漏給他人，以免他人加入或存取您的閘道。",
                qrShow: "點擊顯示 QR code",
                qrHide: "隱藏 QR code",
                tipLead: "使用",
                appName: "云亿连",
                tipMid: "（在應用商店搜尋下載，或在手機上打開此連結）掃描上方的 QR code 加入此閘道，然後新增主機，在主機下新增連接埠，就可以存取目標連接埠。",
                video: "影片教學",
                docs: "文件",
                source: "原始碼",
                logTitle: "存取紀錄",
                time: "時間",
                type: "類型",
                target: "目標",
                result: "結果",
                count: "次數",
                empty: "尚無存取紀錄",
                ok: "成功",
                failed: "失敗"
            },
            ja: {
                htmlLang: "ja",
                name: "日本語",
                langLabel: "言語",
                langAuto: "システムの言語",
                docTitle: "OpenIoTHub ゲートウェイ {product}",
                qrAlt: "このゲートウェイを追加する QR コード",
                qrWarn: "この QR コードをスクリーンショットしたり他人に共有しないでください。不正にゲートウェイへアクセスされる恐れがあります。",
                qrShow: "QR コードを表示",
                qrHide: "QR コードを隠す",
                tipLead: "",
                appName: "云亿连",
                tipMid: "（アプリストアで検索するか、このリンクをスマートフォンで開いてください）で上の QR コードを読み取り、このゲートウェイを追加します。続いてホストを追加し、その下にポートを追加すると、対象のポートに接続できます。",
                video: "動画",
                docs: "ドキュメント",
                source: "ソース",
                logTitle: "アクセスログ",
                time: "時刻",
                type: "種類",
                target: "対象",
                result: "結果",
                count: "回数",
                empty: "アクセスはまだありません",
                ok: "成功",
                failed: "失敗"
            },
            ko: {
                htmlLang: "ko",
                name: "한국어",
                langLabel: "언어",
                langAuto: "시스템 언어",
                docTitle: "OpenIoTHub 게이트웨이 {product}",
                qrAlt: "이 게이트웨이를 추가하는 QR 코드",
                qrWarn: "이 QR 코드를 캡처하거나 타인에게 공유하지 마세요. 권한 없는 사용자가 게이트웨이에 접근할 수 있습니다.",
                qrShow: "QR 코드 표시",
                qrHide: "QR 코드 숨기기",
                tipLead: "",
                appName: "云亿连",
                tipMid: "(앱 스토어에서 검색하거나 휴대폰에서 이 링크를 여세요)으로 위의 QR 코드를 스캔해 이 게이트웨이를 추가하세요. 그런 다음 호스트를 추가하고 그 아래에 포트를 추가하면 대상 포트에 접속할 수 있습니다. ",
                video: "동영상",
                docs: "문서",
                source: "소스",
                logTitle: "접근 로그",
                time: "시간",
                type: "유형",
                target: "대상",
                result: "결과",
                count: "횟수",
                empty: "아직 접근 기록이 없습니다",
                ok: "성공",
                failed: "실패"
            }
        };

        function match(tag) {
            var parts, primary, i;
            if (!tag) return null;
            parts = String(tag).toLowerCase().replace(/_/g, "-").split("-");
            primary = parts[0];
            if (primary === "zh") {
                for (i = 1; i < parts.length; i++) {
                    if (parts[i] === "hant" || parts[i] === "tw" || parts[i] === "hk" || parts[i] === "mo") return "zh-Hant";
                }
                return "zh";
            }
            if (primary === "en" || primary === "ja" || primary === "ko") return primary;
            return null;
        }

        function resolve(list) {
            var i, hit;
            if (!list) return "en";
            for (i = 0; i < list.length; i++) {
                hit = match(list[i]);
                if (hit) return hit;
            }
            return "en";
        }

        function systemLanguages() {
            var out, i;
            if (typeof navigator === "undefined" || !navigator) return ["en"];
            if (navigator.languages && navigator.languages.length) {
                out = [];
                for (i = 0; i < navigator.languages.length; i++) out.push(navigator.languages[i]);
                return out;
            }
            return [navigator.language || "en"];
        }

        function storedMode() {
            var saved;
            try {
                if (typeof localStorage === "undefined") return "auto";
                saved = localStorage.getItem(LANG_KEY);
                if (saved === "auto" || (saved && PACKS[saved])) return saved;
            } catch (e) {}
            return "auto";
        }

        function fill(template) {
            return String(template).split("{product}").join(PRODUCT);
        }

        function packFor(mode) {
            var code = mode === "auto" ? resolve(systemLanguages()) : mode;
            return PACKS[code] || PACKS.en;
        }

        function text(id, value) {
            var el = document.getElementById(id);
            if (el) el.textContent = value;
        }

        function addText(parent, value) {
            parent.appendChild(document.createTextNode(value));
        }

        function addLink(parent, href, label) {
            var a = document.createElement("a");
            a.setAttribute("href", href);
            a.setAttribute("rel", "noopener");
            a.textContent = label;
            parent.appendChild(a);
        }

        function fillTip(pack) {
            var el = document.getElementById("tip");
            if (!el) return;
            while (el.firstChild) el.removeChild(el.firstChild);
            addText(el, pack.tipLead);
            addLink(el, "https://m.malink.cn/s/RNzqia", pack.appName);
            addText(el, pack.tipMid);
            addLink(el, "https://www.bilibili.com/video/BV1Tw9pYJE4B", pack.video);
            addText(el, " ");
            addLink(el, "https://docs.iothub.cloud/typical/index.html#casaoszimaos", pack.docs);
            addText(el, " ");
            addLink(el, SOURCE, pack.source);
        }

        function fillSelect(select, mode, pack) {
            var codes = ["en", "zh", "zh-Hant", "ja", "ko"];
            var i, opt;
            while (select.firstChild) select.removeChild(select.firstChild);
            opt = document.createElement("option");
            opt.value = "auto";
            opt.textContent = pack.langAuto;
            select.appendChild(opt);
            for (i = 0; i < codes.length; i++) {
                opt = document.createElement("option");
                opt.value = codes[i];
                opt.textContent = PACKS[codes[i]].name;
                select.appendChild(opt);
            }
            select.value = mode;
        }

        var qrShown = false;

        function updateQrButton(pack) {
            text("qr-toggle", qrShown ? pack.qrHide : pack.qrShow);
        }

        function apply(mode) {
            var pack = packFor(mode);
            var select = document.getElementById("lang");
            var qr = document.getElementById("qr");
            if (document.documentElement) document.documentElement.lang = pack.htmlLang;
            document.title = fill(pack.docTitle);
            text("lang-label", pack.langLabel);
            text("qr-warn", pack.qrWarn);
            updateQrButton(pack);
            text("log-title", pack.logTitle);
            text("col-time", pack.time);
            text("col-type", pack.type);
            text("col-target", pack.target);
            text("col-result", pack.result);
            text("col-count", pack.count);
            text("access-log-empty", pack.empty);
            if (qr) qr.setAttribute("alt", pack.qrAlt);
            fillTip(pack);
            if (select) fillSelect(select, mode, pack);
            return pack;
        }

        function cell(row, value, cls) {
            var td = document.createElement("td");
            td.textContent = value;
            if (cls) td.className = cls;
            row.appendChild(td);
        }

        function refresh() {
            var table = document.getElementById("access-log-table");
            var body = document.getElementById("access-log-body");
            var empty = document.getElementById("access-log-empty");
            var pack;
            if (!table || !body || !empty) return;
            pack = packFor(storedMode());
            fetch("/api/access-log?limit=50", { cache: "no-store" })
                .then(function (r) { return r.json(); })
                .then(function (data) {
                    var entries = data && Array.isArray(data.entries) ? data.entries : [];
                    var i, entry, row;
                    while (body.firstChild) body.removeChild(body.firstChild);
                    for (i = 0; i < entries.length; i++) {
                        entry = entries[i];
                        row = document.createElement("tr");
                        cell(row, entry.time > 0 ? new Date(entry.time * 1000).toLocaleString(pack.htmlLang) : "-", "nowrap");
                        cell(row, String(entry.type), "nowrap");
                        cell(row, String(entry.target), "target");
                        cell(row, entry.ok ? pack.ok : pack.failed + (entry.error ? ": " + entry.error : ""), entry.ok ? "ok" : "failed");
                        cell(row, String(entry.count));
                        body.appendChild(row);
                    }
                    table.hidden = entries.length === 0;
                    empty.hidden = entries.length !== 0;
                })
                .catch(function () {});
        }

        var initial = storedMode();
        var select = document.getElementById("lang");
        var qrToggle = document.getElementById("qr-toggle");
        apply(initial);
        if (qrToggle && qrToggle.addEventListener) {
            qrToggle.addEventListener("click", function () {
                var qr = document.getElementById("qr");
                qrShown = !qrShown;
                if (qr) {
                    if (qrShown && !qr.getAttribute("src")) {
                        qr.setAttribute("src", qr.getAttribute("data-src") || "/DisplayQrHandler");
                    }
                    qr.hidden = !qrShown;
                    qr.style.display = qrShown ? "block" : "none";
                }
                updateQrButton(packFor(storedMode()));
            });
        }
        if (select && select.addEventListener) {
            select.addEventListener("change", function () {
                try {
                    if (typeof localStorage !== "undefined") localStorage.setItem(LANG_KEY, select.value);
                } catch (e) {}
                apply(select.value || "auto");
                refresh();
            });
        }
        refresh();
        setInterval(refresh, 5000);
        var root = typeof globalThis !== "undefined" ? globalThis : this;
        root.OIH_GW_I18N = { match: match, resolve: resolve };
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
