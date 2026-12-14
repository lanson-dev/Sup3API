package routes

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/sup3"
	"github.com/gin-gonic/gin"
)

// Keep reconciliation available after an operator turns wallet billing off.
func registerAssetBillingAdmin(admin *gin.RouterGroup, stepUp middleware.StepUpAuthMiddleware, store *sup3.Store) {
	g := admin.Group("/assets/billing", func(c *gin.Context) { c.Header("Cache-Control", "no-store") })
	g.GET("/review", func(c *gin.Context) {
		rows, err := store.Reviews(c.Request.Context())
		if err != nil {
			response.InternalError(c, "Cannot list asset billing reviews")
			return
		}
		response.Success(c, rows)
	})
	g.GET("/report", func(c *gin.Context) {
		to := time.Now().UTC()
		var err error
		if s := c.Query("to"); s != "" {
			to, err = time.Parse(time.RFC3339, s)
		}
		from := to.AddDate(0, 0, -30)
		if s := c.Query("from"); s != "" && err == nil {
			from, err = time.Parse(time.RFC3339, s)
		}
		if err != nil || !from.Before(to) || to.Sub(from) > 366*24*time.Hour {
			response.BadRequest(c, "Use RFC3339 timestamps and a positive range up to 366 days")
			return
		}
		items, err := store.BillingReport(c.Request.Context(), from, to)
		if err != nil {
			response.InternalError(c, "Cannot aggregate asset billing")
			return
		}
		response.Success(c, gin.H{"from": from, "to": to, "providers": items})
	})
	g.POST("/review/:job_id", gin.HandlerFunc(stepUp), func(c *gin.Context) {
		subject, ok := middleware.GetAuthSubjectFromContext(c)
		if !ok || subject.UserID <= 0 {
			response.Unauthorized(c, "Administrator required")
			return
		}
		var in struct {
			Charge *float64 `json:"charge_usd"`
			Reason string   `json:"reason"`
		}
		d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 4096))
		d.DisallowUnknownFields()
		if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF || in.Charge == nil {
			response.BadRequest(c, "Expected charge_usd and reason")
			return
		}
		bill, err := store.Reconcile(c.Request.Context(), c.Param("job_id"), subject.UserID, *in.Charge, in.Reason)
		if err != nil {
			var a *sup3.APIError
			if errors.As(err, &a) && a.HTTPStatus >= 400 && a.HTTPStatus < 500 {
				response.ErrorWithDetails(c, a.HTTPStatus, a.Message, a.Code, nil)
			} else {
				response.InternalError(c, "Cannot reconcile asset charge")
			}
			return
		}
		response.Success(c, bill)
	})
}
