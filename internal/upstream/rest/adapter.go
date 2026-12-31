package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"ds-panel/internal/platform"
	"ds-panel/internal/upstream"
)

// Adapter implements upstream.Adapter for PLAN.md 7.2 Generic REST upstreams,
// routing every request through the SSRF-hardened platform.OutboundProxy.
type Adapter struct {
	Loader AccountLoader
	Proxy  *platform.OutboundProxy
}

func (a *Adapter) Version() string { return "generic-rest/v1" }

func (a *Adapter) load(ctx context.Context, accountID string) (ResolvedAccount, error) {
	if a == nil || a.Loader == nil || a.Proxy == nil {
		return ResolvedAccount{}, upstream.ErrNoAdapter
	}
	return a.Loader.Load(ctx, accountID)
}

func (a *Adapter) Capabilities(ctx context.Context, account upstream.AccountRef) (upstream.CapabilitySet, error) {
	acc, err := a.load(ctx, account.AccountID)
	if err != nil {
		return upstream.CapabilitySet{}, err
	}
	clear(acc.Secret)
	return upstream.CapabilitySet{
		Catalog:        true,
		AdapterVersion: a.Version(),
		Cycles:         acc.Config.SupportedCycles(),
		Provision:      true,
		Renew:          true,
		Suspend:        true,
		Resume:         acc.Config.SupportsResume,
		Terminate:      true,
		SyncStatus:     true,
		Idempotent:     true,
		AsyncQuery:     acc.Config.SupportsLookup,
	}, nil
}

func (a *Adapter) call(ctx context.Context, acc ResolvedAccount, method, path, idempotencyKey, opID string, expectedVer int64, body any) (platform.OutboundResponse, error) {
	var rawBody []byte
	if body != nil {
		var err error
		rawBody, err = json.Marshal(body)
		if err != nil {
			return platform.OutboundResponse{}, err
		}
	}
	headers := map[string]string{}
	if idempotencyKey != "" {
		headers["Idempotency-Key"] = idempotencyKey
	}
	if opID != "" {
		headers["X-DS-Operation-Id"] = opID
	}
	if expectedVer > 0 {
		headers["X-DS-Expected-Version"] = strconv.FormatInt(expectedVer, 10)
	}
	var authName, authVal string
	if len(acc.Secret) > 0 {
		if acc.Config.AuthScheme == "header" {
			authName = acc.Config.AuthHeader
			authVal = string(acc.Secret)
		} else {
			authName = "Authorization"
			authVal = "Bearer " + string(acc.Secret)
		}
	}
	return a.Proxy.Do(ctx, platform.OutboundRequest{
		Endpoint:        acc.Endpoint,
		Method:          method,
		Path:            path,
		Headers:         headers,
		AuthHeaderName:  authName,
		AuthHeaderValue: authVal,
		Body:            rawBody,
		Timeout:         time.Duration(acc.Config.TimeoutSeconds) * time.Second,
	})
}

func (a *Adapter) Provision(ctx context.Context, req upstream.ProvisionRequest) (upstream.OperationResult, error) {
	acc, err := a.load(ctx, req.AccountID)
	if err != nil {
		return mapPreCallError(err), nil
	}
	defer clear(acc.Secret)

	mappedCycle, ok := acc.Config.CycleMap[req.Cycle]
	if !ok {
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeRejected,
			ErrorCode:   upstream.ErrInvalidRequest,
			SafeMessage: "billing cycle not allowed by upstream mapping",
		}, nil
	}
	payload := map[string]any{
		"operationId":     req.OperationID,
		"idempotencyKey":  req.IdempotencyKey,
		"serviceId":       req.ServiceID,
		"expectedVersion": req.ExpectedVersion,
		"remoteSku":       req.RemoteSKU,
		"cycle":           mappedCycle,
		"options":         acc.Config.FilterOptions(req.Options),
		"customerRef":     req.CustomerRef,
	}
	resp, err := a.call(ctx, acc, http.MethodPost, "/instances", req.IdempotencyKey, req.OperationID, req.ExpectedVersion, payload)
	return parseMutationResponse("provision", resp, err, nil), nil
}

func (a *Adapter) Renew(ctx context.Context, req upstream.RenewRequest) (upstream.OperationResult, error) {
	if !safePathSeg.MatchString(req.Instance.RemoteID) {
		return upstream.OperationResult{Outcome: upstream.OutcomeRejected, ErrorCode: upstream.ErrInvalidRequest, SafeMessage: "invalid remote instance id"}, nil
	}
	acc, err := a.load(ctx, req.Instance.AccountID)
	if err != nil {
		return mapPreCallError(err), nil
	}
	defer clear(acc.Secret)

	mappedCycle, ok := acc.Config.CycleMap[req.CycleUnit]
	if !ok {
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeRejected,
			ErrorCode:   upstream.ErrInvalidRequest,
			SafeMessage: "renewal cycle not allowed by upstream mapping",
		}, nil
	}
	count := req.CycleCount
	if count <= 0 {
		count = 1
	}
	payload := map[string]any{
		"operationId":       req.OperationID,
		"idempotencyKey":    req.IdempotencyKey,
		"serviceId":         req.ServiceID,
		"expectedVersion":   req.ExpectedVersion,
		"previousExpiresAt": req.PreviousExpiresAt.UTC().Format(time.RFC3339),
		"cycleUnit":         mappedCycle,
		"cycleCount":        count,
		"targetPeriodEnd":   req.TargetPeriodEnd.UTC().Format(time.RFC3339),
	}
	path := "/instances/" + url.PathEscape(req.Instance.RemoteID) + "/renewals"
	resp, err := a.call(ctx, acc, http.MethodPost, path, req.IdempotencyKey, req.OperationID, req.ExpectedVersion, payload)
	prev := req.PreviousExpiresAt.UTC()
	return parseMutationResponse("renew", resp, err, &prev), nil
}

func (a *Adapter) Suspend(ctx context.Context, req upstream.SuspendRequest) (upstream.OperationResult, error) {
	if !safePathSeg.MatchString(req.Instance.RemoteID) {
		return upstream.OperationResult{Outcome: upstream.OutcomeRejected, ErrorCode: upstream.ErrInvalidRequest, SafeMessage: "invalid remote instance id"}, nil
	}
	acc, err := a.load(ctx, req.Instance.AccountID)
	if err != nil {
		return mapPreCallError(err), nil
	}
	defer clear(acc.Secret)

	payload := map[string]any{
		"operationId":     req.OperationID,
		"idempotencyKey":  req.IdempotencyKey,
		"serviceId":       req.ServiceID,
		"expectedVersion": req.ExpectedVersion,
		"reasonCode":      req.ReasonCode,
	}
	path := "/instances/" + url.PathEscape(req.Instance.RemoteID) + "/suspend"
	resp, err := a.call(ctx, acc, http.MethodPost, path, req.IdempotencyKey, req.OperationID, req.ExpectedVersion, payload)
	return parseMutationResponse("suspend", resp, err, nil), nil
}

func (a *Adapter) Resume(ctx context.Context, req upstream.ResumeRequest) (upstream.OperationResult, error) {
	if !safePathSeg.MatchString(req.Instance.RemoteID) {
		return upstream.OperationResult{Outcome: upstream.OutcomeRejected, ErrorCode: upstream.ErrInvalidRequest, SafeMessage: "invalid remote instance id"}, nil
	}
	acc, err := a.load(ctx, req.Instance.AccountID)
	if err != nil {
		return mapPreCallError(err), nil
	}
	defer clear(acc.Secret)

	if !acc.Config.SupportsResume {
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeRejected,
			ErrorCode:   upstream.ErrNotSupported,
			SafeMessage: "upstream does not support resume",
		}, nil
	}
	payload := map[string]any{
		"operationId":     req.OperationID,
		"idempotencyKey":  req.IdempotencyKey,
		"serviceId":       req.ServiceID,
		"expectedVersion": req.ExpectedVersion,
		"reasonCode":      req.ReasonCode,
	}
	path := "/instances/" + url.PathEscape(req.Instance.RemoteID) + "/resume"
	resp, err := a.call(ctx, acc, http.MethodPost, path, req.IdempotencyKey, req.OperationID, req.ExpectedVersion, payload)
	return parseMutationResponse("resume", resp, err, nil), nil
}

func (a *Adapter) Terminate(ctx context.Context, req upstream.TerminateRequest) (upstream.OperationResult, error) {
	if !safePathSeg.MatchString(req.Instance.RemoteID) || req.IntentID == "" {
		return upstream.OperationResult{Outcome: upstream.OutcomeRejected, ErrorCode: upstream.ErrInvalidRequest, SafeMessage: "invalid termination request"}, nil
	}
	acc, err := a.load(ctx, req.Instance.AccountID)
	if err != nil {
		return mapPreCallError(err), nil
	}
	defer clear(acc.Secret)

	payload := map[string]any{
		"operationId":     req.OperationID,
		"idempotencyKey":  req.IdempotencyKey,
		"serviceId":       req.ServiceID,
		"expectedVersion": req.ExpectedVersion,
		"intentId":        req.IntentID,
		"reasonCode":      req.ReasonCode,
	}
	path := "/instances/" + url.PathEscape(req.Instance.RemoteID) + "/termination"
	resp, err := a.call(ctx, acc, http.MethodPost, path, req.IdempotencyKey, req.OperationID, req.ExpectedVersion, payload)
	return parseMutationResponse("terminate", resp, err, nil), nil
}

type restSyncBody struct {
	RemoteID      string `json:"remoteId"`
	Status        string `json:"status"`
	SuspendReason string `json:"suspendReason,omitempty"`
	ExpiresAt     string `json:"expiresAt,omitempty"`
	Revision      int64  `json:"revision"`
	ObservedAt    string `json:"observedAt,omitempty"`
}

func (a *Adapter) SyncStatus(ctx context.Context, ref upstream.InstanceRef) (upstream.ServiceSnapshot, error) {
	if !safePathSeg.MatchString(ref.RemoteID) {
		return upstream.ServiceSnapshot{}, errors.New("invalid remote id")
	}
	acc, err := a.load(ctx, ref.AccountID)
	if err != nil {
		return upstream.ServiceSnapshot{}, err
	}
	defer clear(acc.Secret)

	path := "/instances/" + url.PathEscape(ref.RemoteID)
	resp, err := a.call(ctx, acc, http.MethodGet, path, "", "", 0, nil)
	if err != nil {
		return upstream.ServiceSnapshot{}, err
	}
	now := time.Now().UTC()
	if resp.StatusCode == http.StatusNotFound {
		return upstream.ServiceSnapshot{
			RemoteID:   ref.RemoteID,
			Status:     upstream.StatusUnknown,
			RawStatus:  "not_found",
			ObservedAt: now,
			Found:      false,
		}, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return upstream.ServiceSnapshot{}, errors.New("upstream sync status error")
	}
	var body restSyncBody
	dec := json.NewDecoder(bytes.NewReader(resp.Body))
	if err := dec.Decode(&body); err != nil {
		return upstream.ServiceSnapshot{}, errors.New("invalid sync response JSON")
	}
	if strings.TrimSpace(body.Status) == "" {
		return upstream.ServiceSnapshot{}, errors.New("sync response missing status")
	}
	if body.RemoteID != "" && body.RemoteID != ref.RemoteID {
		return upstream.ServiceSnapshot{}, errors.New("sync response remoteId mismatch")
	}
	snap := upstream.ServiceSnapshot{
		RemoteID:      ref.RemoteID,
		Status:        acc.Config.MapStatus(body.Status),
		RawStatus:     truncateSafe(body.Status, 64),
		SuspendReason: truncateSafe(body.SuspendReason, 32),
		Revision:      body.Revision,
		ObservedAt:    now,
		Found:         true,
	}
	if body.ObservedAt != "" {
		if t, err := time.Parse(time.RFC3339, body.ObservedAt); err == nil {
			snap.ObservedAt = t.UTC()
		}
	}
	if body.ExpiresAt != "" {
		if t, err := time.Parse(time.RFC3339, body.ExpiresAt); err == nil {
			u := t.UTC()
			snap.ExpiresAt = &u
		}
	}
	return snap, nil
}

func (a *Adapter) LookupOperation(ctx context.Context, ref upstream.OperationRef) (upstream.OperationResult, error) {
	acc, err := a.load(ctx, ref.AccountID)
	if err != nil {
		return mapPreCallError(err), nil
	}
	defer clear(acc.Secret)

	if !acc.Config.SupportsLookup {
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeUnknown,
			ErrorCode:   upstream.ErrNotSupported,
			SafeMessage: "upstream does not support operation lookup",
		}, nil
	}
	key := ref.IdempotencyKey
	if key == "" {
		key = ref.RemoteTaskID
	}
	if !safePathSeg.MatchString(key) {
		return upstream.OperationResult{Outcome: upstream.OutcomeUnknown, ErrorCode: upstream.ErrInvalidRequest, SafeMessage: "invalid operation lookup key"}, nil
	}
	path := "/operations/" + url.PathEscape(key)
	resp, err := a.call(ctx, acc, http.MethodGet, path, "", ref.OperationID, 0, nil)
	return parseLookupResponse(ref.Action, resp, err), nil
}

type restOpBody struct {
	Outcome           string `json:"outcome"`
	RemoteID          string `json:"remoteId"`
	RemoteTaskID      string `json:"remoteTaskId"`
	EffectiveAt       string `json:"effectiveAt"`
	ExpiresAt         string `json:"expiresAt"`
	Revision          int64  `json:"revision"`
	RetryAfterSeconds int    `json:"retryAfterSeconds"`
	ErrorCode         string `json:"errorCode"`
	Message           string `json:"message"`
}

func mapPreCallError(err error) upstream.OperationResult {
	switch {
	case errors.Is(err, platform.ErrEndpointDisabled), errors.Is(err, platform.ErrEndpointUnauthorized),
		errors.Is(err, platform.ErrLocalForbidden), errors.Is(err, platform.ErrSSRFBlocked):
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeRejected,
			ErrorCode:   upstream.ErrUnauthorized,
			SafeMessage: "outbound endpoint rejected by security policy",
		}
	default:
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeUnknown,
			ErrorCode:   upstream.ErrUnavailable,
			SafeMessage: "upstream account configuration unavailable",
		}
	}
}

func mapTransportError(err error) upstream.OperationResult {
	switch {
	case errors.Is(err, platform.ErrSSRFBlocked), errors.Is(err, platform.ErrLocalForbidden),
		errors.Is(err, platform.ErrEndpointDisabled), errors.Is(err, platform.ErrEndpointUnauthorized),
		errors.Is(err, platform.ErrRequestTooLarge):
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeRejected,
			ErrorCode:   upstream.ErrUnauthorized,
			SafeMessage: "outbound request blocked by security policy",
		}
	case errors.Is(err, platform.ErrRedirectBlocked):
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeUnknown,
			ErrorCode:   upstream.ErrUnavailable,
			SafeMessage: "upstream redirect blocked; lookup required",
		}
	case errors.Is(err, platform.ErrResponseTooLarge):
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeUnknown,
			ErrorCode:   upstream.ErrInvalidEvidence,
			SafeMessage: "upstream response exceeded size limit",
		}
	default:
		// Timeouts, resets, EOF: NEVER treat as confirmed rejection!
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeUnknown,
			ErrorCode:   upstream.ErrUnavailable,
			SafeMessage: "upstream request interrupted or timed out; lookup required",
		}
	}
}

func parseRetryAfter(h http.Header, bodySeconds int) time.Duration {
	if h != nil {
		if raw := strings.TrimSpace(h.Get("Retry-After")); raw != "" {
			if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
				d := time.Duration(secs) * time.Second
				if d > time.Hour {
					d = time.Hour
				}
				return d
			}
			if t, err := http.ParseTime(raw); err == nil {
				d := time.Until(t)
				if d > 0 {
					if d > time.Hour {
						d = time.Hour
					}
					return d
				}
			}
		}
	}
	if bodySeconds > 0 {
		d := time.Duration(bodySeconds) * time.Second
		if d > time.Hour {
			d = time.Hour
		}
		return d
	}
	return 0
}

func mapWireErrorCode(raw string, fallback upstream.ErrorCode) upstream.ErrorCode {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "invalid_request":
		return upstream.ErrInvalidRequest
	case "unauthorized":
		return upstream.ErrUnauthorized
	case "quota_exceeded":
		return upstream.ErrQuotaExceeded
	case "rate_limited":
		return upstream.ErrRateLimited
	case "unavailable":
		return upstream.ErrUnavailable
	case "not_supported":
		return upstream.ErrNotSupported
	case "conflict":
		return upstream.ErrConflict
	case "not_found":
		return upstream.ErrNotFound
	default:
		return fallback
	}
}

func decodeOpBody(raw []byte) (restOpBody, bool) {
	var b restOpBody
	if len(bytes.TrimSpace(raw)) == 0 {
		return b, false
	}
	if err := json.Unmarshal(raw, &b); err != nil {
		return restOpBody{}, false
	}
	return b, true
}

func parseTimestamps(b restOpBody) (eff *time.Time, exp *time.Time, valid bool) {
	if b.EffectiveAt != "" {
		t, err := time.Parse(time.RFC3339, b.EffectiveAt)
		if err != nil {
			return nil, nil, false
		}
		u := t.UTC()
		eff = &u
	}
	if b.ExpiresAt != "" {
		t, err := time.Parse(time.RFC3339, b.ExpiresAt)
		if err != nil {
			return nil, nil, false
		}
		u := t.UTC()
		exp = &u
	}
	return eff, exp, true
}

func parseMutationResponse(action string, resp platform.OutboundResponse, err error, prevExp *time.Time) upstream.OperationResult {
	if err != nil {
		return mapTransportError(err)
	}
	retryAfter := parseRetryAfter(resp.Headers, 0)
	body, okJSON := decodeOpBody(resp.Body)
	if retryAfter == 0 && okJSON {
		retryAfter = parseRetryAfter(nil, body.RetryAfterSeconds)
	}

	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated:
		if !okJSON {
			return upstream.OperationResult{
				Outcome:     upstream.OutcomeUnknown,
				ErrorCode:   upstream.ErrInvalidEvidence,
				SafeMessage: "invalid JSON in upstream success response",
			}
		}
		eff, exp, okTS := parseTimestamps(body)
		if !okTS {
			return upstream.OperationResult{
				Outcome:     upstream.OutcomeUnknown,
				ErrorCode:   upstream.ErrInvalidEvidence,
				SafeMessage: "invalid timestamp in upstream response",
			}
		}
		outcome := upstream.Outcome(strings.ToLower(strings.TrimSpace(body.Outcome)))
		if outcome == "" {
			outcome = upstream.OutcomeSucceeded
		}
		res := upstream.OperationResult{
			Outcome:      outcome,
			RemoteID:     truncateSafe(body.RemoteID, 128),
			RemoteTaskID: truncateSafe(body.RemoteTaskID, 128),
			EffectiveAt:  eff,
			ExpiresAt:    exp,
			Revision:     body.Revision,
			RetryAfter:   retryAfter,
			ErrorCode:    mapWireErrorCode(body.ErrorCode, ""),
			SafeMessage:  truncateSafe(body.Message, 200),
		}
		if res.Outcome == upstream.OutcomeSucceeded && res.EffectiveAt == nil && (action == "provision" || action == "renew") {
			now := time.Now().UTC()
			res.EffectiveAt = &now
		}
		return upstream.NormalizeResult(action, res, nil, prevExp)

	case http.StatusAccepted:
		if !okJSON || strings.TrimSpace(body.RemoteTaskID) == "" {
			return upstream.OperationResult{
				Outcome:     upstream.OutcomeUnknown,
				ErrorCode:   upstream.ErrInvalidEvidence,
				SafeMessage: "202 accepted response missing remoteTaskId",
			}
		}
		return upstream.NormalizeResult(action, upstream.OperationResult{
			Outcome:      upstream.OutcomePending,
			RemoteID:     truncateSafe(body.RemoteID, 128),
			RemoteTaskID: truncateSafe(body.RemoteTaskID, 128),
			RetryAfter:   retryAfter,
			SafeMessage:  truncateSafe(body.Message, 200),
		}, nil, prevExp)

	case http.StatusTooManyRequests:
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeUnknown,
			ErrorCode:   upstream.ErrRateLimited,
			RetryAfter:  retryAfter,
			SafeMessage: "upstream rate limited; retry after backoff",
		}

	case http.StatusNotImplemented:
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeRejected,
			ErrorCode:   upstream.ErrNotSupported,
			SafeMessage: "upstream does not support this operation",
		}

	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeRejected,
			ErrorCode:   mapWireErrorCode(body.ErrorCode, upstream.ErrInvalidRequest),
			SafeMessage: defaultMsg(body.Message, "upstream rejected invalid request"),
		}

	case http.StatusUnauthorized, http.StatusForbidden:
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeRejected,
			ErrorCode:   upstream.ErrUnauthorized,
			SafeMessage: defaultMsg(body.Message, "upstream rejected credentials"),
		}

	case http.StatusPaymentRequired:
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeRejected,
			ErrorCode:   upstream.ErrQuotaExceeded,
			SafeMessage: defaultMsg(body.Message, "upstream account quota exceeded"),
		}

	case http.StatusNotFound:
		if action == "terminate" {
			// Single 404 NEVER counts as confirmed termination!
			return upstream.OperationResult{
				Outcome:     upstream.OutcomeUnknown,
				ErrorCode:   upstream.ErrNotFound,
				SafeMessage: "termination target returned not_found; manual verification required",
			}
		}
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeRejected,
			ErrorCode:   upstream.ErrNotFound,
			SafeMessage: defaultMsg(body.Message, "upstream resource not found"),
		}

	case http.StatusConflict:
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeRejected,
			ErrorCode:   mapWireErrorCode(body.ErrorCode, upstream.ErrConflict),
			SafeMessage: defaultMsg(body.Message, "upstream conflict"),
		}

	default:
		// 5xx or unexpected status: outcome is unknown (may have committed).
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeUnknown,
			ErrorCode:   upstream.ErrUnavailable,
			RetryAfter:  retryAfter,
			SafeMessage: "upstream returned server error; lookup required",
		}
	}
}

func parseLookupResponse(action string, resp platform.OutboundResponse, err error) upstream.OperationResult {
	if err != nil {
		return mapTransportError(err)
	}
	retryAfter := parseRetryAfter(resp.Headers, 0)
	body, okJSON := decodeOpBody(resp.Body)
	if retryAfter == 0 && okJSON {
		retryAfter = parseRetryAfter(nil, body.RetryAfterSeconds)
	}

	switch resp.StatusCode {
	case http.StatusNotFound:
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeRejected,
			ErrorCode:   upstream.ErrNotFound,
			SafeMessage: "operation not found on upstream",
		}
	case http.StatusNotImplemented:
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeUnknown,
			ErrorCode:   upstream.ErrNotSupported,
			SafeMessage: "upstream does not support operation lookup",
		}
	case http.StatusTooManyRequests:
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeUnknown,
			ErrorCode:   upstream.ErrRateLimited,
			RetryAfter:  retryAfter,
			SafeMessage: "upstream lookup rate limited",
		}
	case http.StatusOK, http.StatusAccepted:
		if !okJSON {
			return upstream.OperationResult{
				Outcome:     upstream.OutcomeUnknown,
				ErrorCode:   upstream.ErrInvalidEvidence,
				SafeMessage: "invalid JSON in upstream lookup response",
			}
		}
		eff, exp, okTS := parseTimestamps(body)
		if !okTS {
			return upstream.OperationResult{
				Outcome:     upstream.OutcomeUnknown,
				ErrorCode:   upstream.ErrInvalidEvidence,
				SafeMessage: "invalid timestamp in upstream lookup response",
			}
		}
		outcome := upstream.Outcome(strings.ToLower(strings.TrimSpace(body.Outcome)))
		if outcome == "" && resp.StatusCode == http.StatusAccepted {
			outcome = upstream.OutcomePending
		}
		res := upstream.OperationResult{
			Outcome:      outcome,
			RemoteID:     truncateSafe(body.RemoteID, 128),
			RemoteTaskID: truncateSafe(body.RemoteTaskID, 128),
			EffectiveAt:  eff,
			ExpiresAt:    exp,
			Revision:     body.Revision,
			RetryAfter:   retryAfter,
			ErrorCode:    mapWireErrorCode(body.ErrorCode, ""),
			SafeMessage:  truncateSafe(body.Message, 200),
		}
		if action != "" {
			return upstream.NormalizeResult(action, res, nil, nil)
		}
		return res
	default:
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeUnknown,
			ErrorCode:   upstream.ErrUnavailable,
			RetryAfter:  retryAfter,
			SafeMessage: "upstream lookup unavailable",
		}
	}
}

func truncateSafe(s string, max int) string {
	s = strings.TrimSpace(s)
	s = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return ' '
		}
		return r
	}, s)
	if len(s) > max {
		return s[:max]
	}
	return s
}

func defaultMsg(msg, fallback string) string {
	msg = truncateSafe(msg, 200)
	if msg == "" {
		return fallback
	}
	return msg
}

func classifyCatalogTransportErr(err error, status int) error {
	cat := upstream.CatUpstreamUnreachable
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		cat = upstream.CatTimeout
	case errors.Is(err, platform.ErrResponseTooLarge):
		cat = upstream.CatResponseTooLarge
	case errors.Is(err, platform.ErrRedirectBlocked), errors.Is(err, platform.ErrSSRFBlocked),
		errors.Is(err, platform.ErrLocalForbidden), errors.Is(err, platform.ErrEndpointUnauthorized),
		errors.Is(err, platform.ErrEndpointDisabled), errors.Is(err, platform.ErrInvalidOutboundPath):
		cat = upstream.CatEndpointInvalid
	}
	return &upstream.CatalogError{Stage: upstream.StageGroups, Category: cat, HTTPStatus: status, Err: err}
}

func (a *Adapter) ListCatalog(ctx context.Context, account upstream.AccountRef) ([]upstream.CatalogItem, error) {
	acc, err := a.load(ctx, account.AccountID)
	if err != nil {
		return nil, classifyCatalogTransportErr(err, 0)
	}
	defer clear(acc.Secret)
	resp, err := a.call(ctx, acc, http.MethodGet, "/catalog", "", "", 0, nil)
	if err != nil {
		return nil, classifyCatalogTransportErr(err, resp.StatusCode)
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, &upstream.CatalogError{Stage: upstream.StageLogin, Category: upstream.CatAuthFailed, HTTPStatus: resp.StatusCode, Err: errors.New("catalog authentication failed")}
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return nil, upstream.ErrUnsupported
	case http.StatusOK:
		items, err := upstream.DecodeCatalog(resp.Body)
		if err != nil {
			if !json.Valid(resp.Body) {
				ct := strings.ToLower(resp.Headers.Get("Content-Type"))
				trimmed := strings.ToLower(strings.TrimSpace(string(resp.Body[:min(len(resp.Body), 128)])))
				if strings.Contains(ct, "text/html") || strings.HasPrefix(trimmed, "<!doctype html") || strings.HasPrefix(trimmed, "<html") {
					return nil, &upstream.CatalogError{Stage: upstream.StageGroups, Category: upstream.CatEndpointInvalid, HTTPStatus: resp.StatusCode, Err: err}
				}
				return nil, &upstream.CatalogError{Stage: upstream.StageGroups, Category: upstream.CatUpstreamUnrecognized, HTTPStatus: resp.StatusCode, Err: err}
			}
			return nil, &upstream.CatalogError{Stage: upstream.StageValidate, Category: upstream.CatCatalogInvalid, HTTPStatus: resp.StatusCode, Err: err}
		}
		for i, item := range items {
			costs := map[string]string{}
			for local, remote := range acc.Config.CycleMap {
				if cost, ok := item.Costs[remote]; ok {
					costs[local] = cost
				}
			}
			items[i].Costs = costs
		}
		return items, nil
	default:
		return nil, &upstream.CatalogError{Stage: upstream.StageGroups, Category: upstream.CatUpstreamUnrecognized, HTTPStatus: resp.StatusCode, Err: errors.New("catalog request failed")}
	}
}

func (a *Adapter) TestCatalog(ctx context.Context, account upstream.AccountRef) (upstream.CatalogOverview, error) {
	items, err := a.ListCatalog(ctx, account)
	if err != nil {
		return upstream.CatalogOverview{}, err
	}
	groups := map[string]bool{}
	for _, item := range items {
		if item.Group != "" {
			groups[item.Group] = true
		}
	}
	return upstream.CatalogOverview{Groups: len(groups), Products: len(items)}, nil
}
