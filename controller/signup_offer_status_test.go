package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGetSignupOfferStatusReturnsUnknownWithoutPostgreSQL(t *testing.T) {
	previousDatabaseType := common.MainDatabaseType()
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() { common.SetMainDatabaseType(previousDatabaseType) })

	engine := gin.New()
	engine.Use(middleware.DisableCache())
	engine.GET("/api/signup-offer/status", GetSignupOfferStatus)
	request := httptest.NewRequest(http.MethodGet, "/api/signup-offer/status?aff=synthetic-aff", nil)
	response := httptest.NewRecorder()

	engine.ServeHTTP(response, request)

	require.Equal(t, http.StatusOK, response.Code)
	require.JSONEq(t, `{"success":true,"data":{"status":"unknown"}}`, response.Body.String())
	require.Equal(t, "no-store, no-cache, must-revalidate, private, max-age=0", response.Header().Get("Cache-Control"))
}

func TestGetSignupOfferStatusRejectsOversizedAffCodeWithoutLookup(t *testing.T) {
	engine := gin.New()
	engine.GET("/api/signup-offer/status", GetSignupOfferStatus)
	request := httptest.NewRequest(http.MethodGet, "/api/signup-offer/status?aff=123456789012345678901234567890123", nil)
	response := httptest.NewRecorder()

	engine.ServeHTTP(response, request)

	require.Equal(t, http.StatusOK, response.Code)
	require.JSONEq(t, `{"success":true,"data":{"status":"unknown"}}`, response.Body.String())
}
