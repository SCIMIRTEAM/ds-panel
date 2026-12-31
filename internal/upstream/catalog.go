package upstream

import (
	"context"
	"encoding/json"
	"errors"
	"time"
	"unicode/utf8"

	"ds-panel/internal/platform"
	sdkv1 "ds-panel/sdk/v1"
)

type CatalogItem = sdkv1.CatalogItem

const (
	StageLogin         = "login"
	StageGroups        = "groups"
	StageProductConfig = "product_config"
	StageValidate      = "validate"
	StageSave          = "save"

	CatAuthFailed           = "auth_failed"
	CatTimeout              = "timeout"
	CatResponseTooLarge     = "response_too_large"
	CatEndpointInvalid      = "endpoint_invalid"
	CatUpstreamUnrecognized = "upstream_unrecognized"
	CatCatalogInvalid       = "catalog_invalid"
	CatUpstreamRejected     = "upstream_rejected"
	CatUpstreamUnreachable  = "upstream_unreachable"
	CatCatalogUnsupported   = "catalog_unsupported"
	CatSaveFailed           = "save_failed"
)

// CatalogOverview summarizes a read-only catalog probe without persisting data.
type CatalogOverview struct {
	Groups   int `json:"groups"`
	Products int `json:"products"`
}

// CatalogTester performs a read-only login and catalog overview check.
type CatalogTester interface {
	TestCatalog(context.Context, AccountRef) (CatalogOverview, error)
}

// CatalogError carries sanitized diagnostic metadata for catalog operations.
// It never stores credentials, tokens, URLs, queries, or raw bodies.
type CatalogError struct {
	Stage      string
	Category   string
	HTTPStatus int
	Err        error
}

func (e *CatalogError) Error() string {
	if e == nil {
		return ""
	}
	return "catalog " + e.Stage + " " + e.Category
}

func (e *CatalogError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func CatalogFailureMessage(category string) string {
	switch category {
	case CatAuthFailed:
		return "登录失败"
	case CatTimeout:
		return "请求超时"
	case CatResponseTooLarge:
		return "响应过大"
	case CatEndpointInvalid:
		return "接口地址不对"
	case CatUpstreamUnrecognized:
		return "上游返回无法识别"
	case CatCatalogInvalid:
		return "目录数据无效"
	case CatUpstreamRejected:
		return "上游拒绝请求"
	case CatUpstreamUnreachable:
		return "无法连接上游"
	case CatCatalogUnsupported:
		return "该上游未提供商品目录接口"
	case CatSaveFailed:
		return "目录保存失败"
	default:
		return "拉取失败，请检查上游配置或稍后重试。"
	}
}

// CatalogIssue is the sanitized last-failure summary persisted for display.
type CatalogIssue struct {
	Code    string     `json:"code"`
	Stage   string     `json:"stage,omitempty"`
	Status  int        `json:"status,omitempty"`
	Message string     `json:"message"`
	At      *time.Time `json:"at,omitempty"`
}

func ValidCatalogStage(stage string) bool {
	switch stage {
	case StageLogin, StageGroups, StageProductConfig, StageValidate, StageSave:
		return true
	}
	return false
}

// ClassifyCatalogError normalizes an adapter or transport error into a
// sanitized CatalogError carrying only stage, category and HTTP status.
func ClassifyCatalogError(stage string, err error) *CatalogError {
	if err == nil {
		return nil
	}
	var ce *CatalogError
	if errors.As(err, &ce) {
		copied := *ce
		if !ValidCatalogStage(copied.Stage) {
			if ValidCatalogStage(stage) {
				copied.Stage = stage
			} else {
				copied.Stage = StageGroups
			}
		}
		if copied.Category == "" {
			copied.Category = CatUpstreamUnrecognized
		}
		return &copied
	}
	if !ValidCatalogStage(stage) {
		stage = StageGroups
	}
	cat := CatUpstreamUnrecognized
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		cat = CatTimeout
	case errors.Is(err, platform.ErrResponseTooLarge):
		cat = CatResponseTooLarge
	case errors.Is(err, ErrUnsupported):
		cat = CatCatalogUnsupported
	case errors.Is(err, platform.ErrRedirectBlocked), errors.Is(err, platform.ErrSSRFBlocked),
		errors.Is(err, platform.ErrLocalForbidden), errors.Is(err, platform.ErrEndpointUnauthorized),
		errors.Is(err, platform.ErrEndpointDisabled), errors.Is(err, platform.ErrInvalidOutboundPath):
		cat = CatEndpointInvalid
	}
	var status int
	var sc interface{ StatusCode() int }
	if errors.As(err, &sc) {
		status = sc.StatusCode()
	}
	return &CatalogError{Stage: stage, Category: cat, HTTPStatus: status, Err: err}
}

// CatalogLister is optional. An empty slice explicitly means an empty catalog.
// A nil result or malformed snapshot must never be treated as an empty catalog.
type CatalogLister interface {
	ListCatalog(context.Context, AccountRef) ([]CatalogItem, error)
}

func DecodeCatalog(raw []byte) ([]CatalogItem, error) {
	// Distinguish explicit zero stock and hidden items from missing fields.
	var result struct {
		Items []struct {
			CatalogItem
			Stock     *int  `json:"stock"`
			Available *bool `json:"available"`
		} `json:"items"`
	}
	if !utf8.Valid(raw) || json.Unmarshal(raw, &result) != nil || result.Items == nil {
		return nil, errors.New("invalid catalog response")
	}
	items := make([]CatalogItem, len(result.Items))
	for i, row := range result.Items {
		if row.Stock == nil || row.Available == nil {
			return nil, errors.New("missing catalog availability")
		}
		items[i] = row.CatalogItem
		items[i].Stock = *row.Stock
		items[i].Available = *row.Available
	}
	return items, nil
}
