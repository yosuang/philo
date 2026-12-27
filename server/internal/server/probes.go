package server

import (
	"context"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/yosuang/philo/server/api"
	"github.com/yosuang/philo/server/pkg/protocol"
)

func (s *Server) handleLivez(c *echo.Context) error {
	return c.JSON(http.StatusOK, map[string]string{
		"status": "ok",
	})
}

func (s *Server) handleReadyz(c *echo.Context) error {
	if s.draining != nil && s.draining.Load() {
		return c.JSON(http.StatusServiceUnavailable, protocol.HealthResponse{
			Status: "draining",
			Driver: s.storeDriver,
		})
	}
	return s.GetHealth(c)
}

func (s *Server) handleOpenAPISpec(c *echo.Context) error {
	return c.Blob(http.StatusOK, "application/yaml; charset=utf-8", api.OpenAPISpec)
}

func (s *Server) GetHealth(c *echo.Context) error {
	pingCtx, cancel := context.WithTimeout(c.Request().Context(), 2*time.Second)
	err := s.service.Ping(pingCtx)
	cancel()
	if err != nil {
		return c.JSON(http.StatusServiceUnavailable, protocol.HealthResponse{
			Status: "unavailable",
			Driver: s.storeDriver,
		})
	}
	return c.JSON(http.StatusOK, protocol.HealthResponse{
		Status: "ok",
		Driver: s.storeDriver,
	})
}
