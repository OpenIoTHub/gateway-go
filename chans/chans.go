package chans

import "github.com/OpenIoTHub/gateway-go/v2/models"

// ClientTaskChan 传入访问者的ipv6监听ip+端口，任务从本chan接受配置创建客户端。
// 带缓冲：发送方（GetIPv6Addr 的处理）不等回连任务，队列满了就丢弃。
var ClientTaskChan = make(chan models.Ipv6ClientHandleTask, 16)
