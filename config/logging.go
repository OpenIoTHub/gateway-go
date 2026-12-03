package config

import (
	"io"
	"log"
	"os"

	"github.com/OpenIoTHub/gateway-go/v2/models"
)

// SetupLogging 根据配置初始化日志输出目标。
// 日志文件打不开时只告警、继续用其余的输出：守护进程不该因为日志路径不可写而反复崩溃重启。
func SetupLogging(logConfig *models.LogConfig) {
	if logConfig == nil {
		return
	}
	var writers []io.Writer
	if logConfig.EnableStdout {
		writers = append(writers, os.Stdout)
	}
	if logConfig.LogFilePath != "" {
		f, err := os.OpenFile(logConfig.LogFilePath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0644)
		if err != nil {
			log.Printf("打开日志文件失败，不写日志文件: %v", err)
		} else {
			writers = append(writers, f)
		}
	}
	if len(writers) > 0 {
		log.SetOutput(io.MultiWriter(writers...))
	}
}
