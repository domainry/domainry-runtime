package http

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	capacityplatform "github.com/domainry/domainry-foundation/capacity"
)

func (s *HTTPRouter) withListenerRouteGroupPolicy(group ListenerRouteGroup, next http.Handler) http.Handler {
	policy := s.listenerGroupPolicies[group]
	controller := s.listenerGroupCapacity[group]
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		if s.httpMetrics != nil {
			defer func() {
				s.httpMetrics.ObserveListenerGroup(string(group), recorder.status, listenerMutationRequest(r))
			}()
		}
		w = recorder
		if s.securityAdmission != nil {
			peer := s.requestPeerAddress(r)
			if peer == "" {
				s.appendSecurityAudit(r, "security_admission_identity_unavailable", "Runtime could not resolve the directly connected peer address", map[string]any{"group": group})
				writeError(w, r, http.StatusServiceUnavailable, "security.admission_identity_unavailable")
				return
			}
			allowed, retryAfter, err := s.securityAdmission.AllowIP(r.Context(), peer)
			if err != nil {
				s.appendSecurityAudit(r, "security_admission_unavailable", "Runtime security admission backend unavailable", map[string]any{"group": group})
				writeError(w, r, http.StatusServiceUnavailable, "security.admission_unavailable")
				return
			}
			if !allowed {
				seconds := int64((retryAfter + time.Second - 1) / time.Second)
				if seconds < 1 {
					seconds = 1
				}
				w.Header().Set("Retry-After", strconv.FormatInt(seconds, 10))
				s.appendSecurityAudit(r, "security_ip_blocked", "Runtime rejected a temporarily blocked peer", map[string]any{"group": group, "peer": peer})
				writeError(w, r, http.StatusForbidden, "security.ip_blocked")
				return
			}
		}
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" && len(policy.AllowedOrigins) > 0 && !corsOriginAllowed(policy.AllowedOrigins, origin) {
			writeError(w, r, http.StatusForbidden, "cors.origin_denied")
			return
		}
		if policy.MaxJSONBodyBytes > 0 && r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, policy.MaxJSONBodyBytes)
		}
		if !s.allowListenerRateLimit(w, r, group, policy) {
			return
		}
		if controller != nil && !capacityProbePath(r.URL.Path) {
			principal := s.principalFromRequest(r)
			tenantID := strings.TrimSpace(principal.TenantID)
			if tenantID == "" {
				tenantID = tenantIDFromRequest(r)
			}
			lease, decision := controller.Acquire(r.Context(), capacityplatform.Request{
				TenantID:  tenantID,
				UseCase:   string(group) + ":" + capacityUseCase(r, r.URL.Path),
				Essential: capacityEssentialRequest(r.Method, r.URL.Path),
				Retry:     capacityRetryRequest(r.URL.Path),
			})
			if !decision.Allowed {
				retrySeconds := int64((decision.RetryAfter + time.Second - 1) / time.Second)
				if retrySeconds < 1 {
					retrySeconds = 1
				}
				w.Header().Set("Retry-After", strconv.FormatInt(retrySeconds, 10))
				s.appendSecurityAudit(r, "listener_rate_limited", "Runtime listener rate limit denied", map[string]any{
					"group":       group,
					"audit_class": policy.AuditClass,
				})
				writeError(w, r, http.StatusTooManyRequests, "capacity.listener_rate_limited")
				return
			}
			defer lease.Release()
		}
		longLived := s.longLivedProjectHTTPRequest(r)
		if longLived {
			// Streaming ProjectHTTP routes own their inactivity policy. A zero
			// deadline keeps Go's listener-wide WriteTimeout from truncating an
			// otherwise healthy stream while client cancellation still propagates
			// through the request context.
			_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		}
		ctx := r.Context()
		if policy.RequestTimeout > 0 && !longLived {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, policy.RequestTimeout)
			defer cancel()
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *HTTPRouter) allowListenerRateLimit(w http.ResponseWriter, r *http.Request, group ListenerRouteGroup, policy ListenerRouteGroupPolicy) bool {
	if s.rateLimiter == nil || (policy.RateLimitPerMinute <= 0 && policy.IPRateLimitPerMinute <= 0) || capacityProbePath(r.URL.Path) {
		return true
	}
	if policy.RateLimitPerMinute > 0 {
		decision, err := s.rateLimiter.Allow(r.Context(), "http_listener:"+string(group), policy.RateLimitPerMinute, time.Minute)
		if err != nil {
			w.Header().Set("Retry-After", "1")
			s.appendSecurityAudit(r, "listener_rate_limit_unavailable", "Runtime listener rate-limit backend unavailable", map[string]any{
				"group": group, "audit_class": policy.AuditClass,
			})
			writeError(w, r, http.StatusServiceUnavailable, "capacity.listener_rate_limit_unavailable")
			return false
		}
		if !decision.Allowed {
			retrySeconds := int64((decision.RetryAfter + time.Second - 1) / time.Second)
			if retrySeconds < 1 {
				retrySeconds = 1
			}
			w.Header().Set("Retry-After", strconv.FormatInt(retrySeconds, 10))
			s.appendSecurityAudit(r, "listener_rate_limited", "Runtime listener rate limit denied", map[string]any{
				"group": group, "audit_class": policy.AuditClass,
			})
			writeError(w, r, http.StatusTooManyRequests, "capacity.listener_rate_limited")
			return false
		}
	}
	if policy.IPRateLimitPerMinute <= 0 || capacityProbePath(r.URL.Path) {
		return true
	}
	peer := s.requestPeerAddress(r)
	if peer == "" {
		// Missing peer identity is unsafe for an IP keyed policy. Fail closed.
		s.appendSecurityAudit(r, "listener_ip_rate_limit_denied", "Runtime could not resolve the directly connected peer address", map[string]any{
			"group": group, "audit_class": policy.AuditClass, "reason": "peer_address_missing",
		})
		writeError(w, r, http.StatusServiceUnavailable, "capacity.listener_ip_identity_unavailable")
		return false
	}
	ipDecision, err := s.rateLimiter.Allow(r.Context(), "http_listener_ip:"+string(group)+":"+peer, policy.IPRateLimitPerMinute, time.Minute)
	if err != nil {
		w.Header().Set("Retry-After", "1")
		s.appendSecurityAudit(r, "listener_ip_rate_limit_unavailable", "Runtime listener IP rate-limit backend unavailable", map[string]any{
			"group": group, "audit_class": policy.AuditClass,
		})
		writeError(w, r, http.StatusServiceUnavailable, "capacity.listener_ip_rate_limit_unavailable")
		return false
	}
	if !ipDecision.Allowed {
		retrySeconds := int64((ipDecision.RetryAfter + time.Second - 1) / time.Second)
		if retrySeconds < 1 {
			retrySeconds = 1
		}
		w.Header().Set("Retry-After", strconv.FormatInt(retrySeconds, 10))
		s.appendSecurityAudit(r, "listener_ip_rate_limited", "Runtime listener IP rate limit denied", map[string]any{
			"group": group, "audit_class": policy.AuditClass,
		})
		writeError(w, r, http.StatusTooManyRequests, "capacity.listener_ip_rate_limited")
		return false
	}
	return true
}

func requestPeerAddress(r *http.Request) string {
	if r == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func (s *HTTPRouter) requestPeerAddress(r *http.Request) string {
	peer := requestPeerAddress(r)
	if r == nil || peer == "" || !s.isTrustedProxy(peer) {
		return peer
	}
	// Walk the chain from the trusted edge toward the client. The first
	// address outside the configured proxy networks is the client identity.
	forwarded := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
	for i := len(forwarded) - 1; i >= 0; i-- {
		candidate := strings.TrimSpace(forwarded[i])
		if candidate == "" {
			continue
		}
		if !s.isTrustedProxy(candidate) {
			return candidate
		}
	}
	if candidate := strings.TrimSpace(r.Header.Get("X-Real-IP")); candidate != "" && !s.isTrustedProxy(candidate) {
		return candidate
	}
	return peer
}

func (s *HTTPRouter) isTrustedProxy(value string) bool {
	address, err := netip.ParseAddr(strings.TrimSpace(value))
	if err != nil {
		return false
	}
	for _, prefix := range s.trustedProxyCIDRs {
		if prefix.Contains(address.Unmap()) {
			return true
		}
	}
	return false
}

func corsOriginAllowed(allowedOrigins []string, origin string) bool {
	for _, allowed := range allowedOrigins {
		allowed = strings.TrimSpace(allowed)
		if allowed == "*" || strings.EqualFold(allowed, origin) {
			return true
		}
	}
	return false
}

func listenerMutationRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	switch r.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}
