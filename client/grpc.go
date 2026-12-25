package client

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/OpenIoTHub/gateway-go/v2/config"
	"github.com/OpenIoTHub/gateway-go/v2/services"
	pb "github.com/OpenIoTHub/openiothub_grpc_api/pb-go/proto/gateway"
	"github.com/OpenIoTHub/utils/v2/models"
	"google.golang.org/grpc"
	"google.golang.org/grpc/reflection"
	"google.golang.org/protobuf/types/known/emptypb"
)

// GRpcPort 是本地 gRPC（GatewayLoginManager）的监听端口，也是 mDNS 里广播的端口。
// 可以用环境变量 GatewayGrpcPort 改掉（同一台机器上跑多个网关时用），与其他实现的网关一致。
var GRpcPort = 55443

const grpcPortEnv = "GatewayGrpcPort"

func grpcPort() int {
	value := os.Getenv(grpcPortEnv)
	if value == "" {
		return GRpcPort
	}
	port, err := strconv.Atoi(value)
	if err != nil || port <= 0 || port > 65535 {
		log.Printf("忽略无效的 %s=%q", grpcPortEnv, value)
		return GRpcPort
	}
	return port
}

type LoginManager struct {
	pb.UnimplementedGatewayLoginManagerServer
}

var (
	grpcMu     sync.Mutex
	grpcServer *grpc.Server
)

func startGRPC() {
	port := grpcPort()
	if port <= 0 {
		return
	}
	s := grpc.NewServer()
	pb.RegisterGatewayLoginManagerServer(s, &LoginManager{})

	lis, err := net.Listen("tcp", fmt.Sprintf("%s:%d", config.GRpcAddr, port))
	if err != nil {
		log.Printf("gRPC 监听失败: %v", err)
		return
	}
	grpcMu.Lock()
	grpcServer = s
	grpcMu.Unlock()
	actualPort := lis.Addr().(*net.TCPAddr).Port
	log.Printf("Grpc 监听端口: %d\n", actualPort)
	reflection.Register(s)
	go registerGatewayMDNS(actualPort)
	if err := s.Serve(lis); err != nil {
		log.Printf("gRPC 服务失败: %v", err)
	}
}

func stopGRPC() {
	grpcMu.Lock()
	s := grpcServer
	grpcServer = nil
	grpcMu.Unlock()
	if s != nil {
		s.Stop()
	}
}

func (lm *LoginManager) CheckGatewayLoginStatus(ctx context.Context, in *emptypb.Empty) (*pb.LoginResponse, error) {
	return &pb.LoginResponse{
		Code:        0,
		Message:     "网关登录状态",
		LoginStatus: services.GatewayManager.Loged(),
	}, nil
}

func (lm *LoginManager) LoginServerByToken(ctx context.Context, in *pb.Token) (*pb.LoginResponse, error) {
	if services.GatewayManager.Loged() && !IsLibrary {
		return &pb.LoginResponse{
			Code:        1,
			Message:     "网关已经登录服务器",
			LoginStatus: services.GatewayManager.Loged(),
		}, nil
	}
	rawToken := strings.TrimSpace(in.Value)
	tokenModel, err := models.DecodeUnverifiedToken(rawToken)
	if err != nil || strings.TrimSpace(tokenModel.RunId) == "" || strings.TrimSpace(tokenModel.Host) == "" {
		if err == nil {
			err = errors.New("token 缺少 RunId 或 Host")
		}
		log.Println(err.Error())
		return &pb.LoginResponse{
			Code:        1,
			Message:     "token错误",
			LoginStatus: services.GatewayManager.Loged(),
		}, err
	}
	if err := services.GatewayManager.AddServer(rawToken); err != nil {
		return &pb.LoginResponse{
			Code:        1,
			Message:     err.Error(),
			LoginStatus: services.GatewayManager.Loged(),
		}, nil
	}
	if err := config.SetToken(tokenModel.RunId, rawToken); err != nil {
		log.Printf("保存配置文件失败: %v", err)
	}
	return &pb.LoginResponse{
		Code:        0,
		Message:     "登录成功！",
		LoginStatus: services.GatewayManager.Loged(),
	}, nil
}
