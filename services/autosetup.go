//go:build !go1.27 || http2legacy

package services

import (
	"context"
	"crypto/tls"
	"fmt"
	"log"
	"net/url"
	"time"

	"github.com/OpenIoTHub/gateway-go/v2/config"
	"github.com/OpenIoTHub/gateway-go/v2/utils/qr"
	pb "github.com/OpenIoTHub/openiothub_grpc_api/pb-go/proto/manager"
	"github.com/OpenIoTHub/utils/v2/models"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/protobuf/types/known/emptypb"
)

const (
	ioTManagerAddr     = "api.iot-manager.iothub.cloud:50051"
	ioTManagerTimeout  = 20 * time.Second
	qrCodeURLParamId   = "id"
	qrCodeURLParamHost = "host"
)

// AutoLoginAndDisplayQRCode 通过远程 API 自动创建 JWT 并登录，同时展示二维码供用户扫码绑定
func AutoLoginAndDisplayQRCode() error {
	conn, err := grpc.NewClient(ioTManagerAddr, grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{})))
	if err != nil {
		return fmt.Errorf("grpc.NewClient: %w", err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), ioTManagerTimeout)
	defer cancel()
	rst, err := pb.NewPublicApiClient(conn).GenerateJwtQRCodePair(ctx, &emptypb.Empty{})
	if err != nil {
		return fmt.Errorf("GenerateJwtQRCodePair: %w", err)
	}
	tokenModel, err := models.DecodeUnverifiedToken(rst.GatewayJwt)
	if err != nil {
		return fmt.Errorf("decode token failed: %w", err)
	}
	if err := GatewayManager.AddServer(rst.GatewayJwt); err != nil {
		return err
	}
	// 从这里开始网关已经登录，后面的步骤出错都不再算自动登录失败（否则调用方会重试、再领一个 token）
	if err := config.SetToken(tokenModel.RunId, rst.GatewayJwt); err != nil {
		log.Printf("保存配置文件失败，重启后需要重新绑定: %v", err)
	}
	// 二维码里的 id / host 以管理后端给出的为准，缺失时用 token 里的
	runId, host := tokenModel.RunId, tokenModel.Host
	if qrs, err := url.ParseRequestURI(rst.QRCodeForMobileAdd); err != nil {
		log.Printf("解析 QRCodeForMobileAdd 失败: %v", err)
	} else {
		if id := qrs.Query().Get(qrCodeURLParamId); id != "" {
			runId = id
			host = qrs.Query().Get(qrCodeURLParamHost)
		}
	}
	if err := qr.DisplayQRCodeById(runId, host); err != nil {
		log.Printf("显示二维码失败: %v", err)
	}
	return nil
}
