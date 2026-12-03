// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package nrf registers the LMF in the NRF (Nnrf_NFManagement, TS 29.510
// clause 5.2) and discovers AMFs (Nnrf_NFDiscovery, clause 5.3).
package nrf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TOSSI-Foundation/Tossi-libs/openapi/models"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/config"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/sbi"
)

// Nlmf_Location API version served (TS 29.572 Rel-18, OpenAPI 1.3.4).
const (
	LocationAPIVersion = "v1"
	LocationAPIFull    = "1.3.4"
	ServiceInstanceID  = "nlmf-loc-1"
)

// Callback paths the AMF posts N1 and N2 notifications to. They are given to
// the AMF as default notification subscriptions (TS 29.518 clauses
// 5.2.2.3.5.3, 5.2.2.3.6.3 and 5.2.2.4.4.2).
const (
	N1NotifyPath = "/nlmf-callback/v1/n1-message-notify"
	N2NotifyPath = "/nlmf-callback/v1/n2-info-notify"
)

// SupportedGADShapes are the shapes the LMF can produce.
var SupportedGADShapes = []models.SupportedGADShapes{
	models.SUPPORTEDGADSHAPES_POINT,
	models.SUPPORTEDGADSHAPES_POINT_UNCERTAINTY_CIRCLE,
	models.SUPPORTEDGADSHAPES_POINT_UNCERTAINTY_ELLIPSE,
	models.SUPPORTEDGADSHAPES_POINT_ALTITUDE,
	models.SUPPORTEDGADSHAPES_POINT_ALTITUDE_UNCERTAINTY,
}

// Profile builds the NF profile of the LMF (TS 29.510 clause 6.1.6.2.2).
func Profile(c *config.Config) models.NFProfile {
	scheme := models.UriScheme(c.Sbi.Scheme)
	port := int32(c.Sbi.Port)
	tcp := models.TRANSPORTPROTOCOL_TCP
	subscriptions := notificationSubscriptions(c.ApiRoot())

	service := models.NFService{
		ServiceInstanceId: ServiceInstanceID,
		ServiceName:       models.SERVICENAME_NLMF_LOC,
		Versions:          []models.NFServiceVersion{{ApiVersionInUri: LocationAPIVersion, ApiFullVersion: LocationAPIFull}},
		Scheme:            scheme,
		NfServiceStatus:   models.NFSERVICESTATUS_REGISTERED,
		// The subscriptions are given on the service as well, so they reach
		// AMFs that only read service level subscriptions.
		DefaultNotificationSubscriptions: subscriptions,
		AllowedNfTypes:                   []models.NFType{models.NFTYPE_AMF, models.NFTYPE_GMLC, models.NFTYPE_LMF},
	}
	endpoint := models.IpEndPoint{Transport: &tcp, Port: &port}

	profile := models.NFProfile{
		NfInstanceId:                     c.NfInstanceID,
		NfType:                           models.NFTYPE_LMF,
		NfStatus:                         models.NFSTATUS_REGISTERED,
		DefaultNotificationSubscriptions: subscriptions,
	}
	profile.SetNfInstanceName("tossi-lmf")
	profile.SetHeartBeatTimer(c.HeartbeatSeconds)
	for _, p := range c.PlmnList {
		profile.PlmnList = append(profile.PlmnList, models.PlmnId{Mcc: p.Mcc, Mnc: p.Mnc})
	}
	if ip := net.ParseIP(c.Sbi.RegisterAddress); ip != nil && ip.To4() != nil {
		address := ip.String()
		profile.Ipv4Addresses = []string{address}
		endpoint.Ipv4Address = &address
	} else if ip != nil {
		address := ip.String()
		profile.Ipv6Addresses = []string{address}
		endpoint.Ipv6Address = &address
	} else {
		profile.SetFqdn(c.Sbi.RegisterAddress)
		service.SetFqdn(c.Sbi.RegisterAddress)
	}
	service.IpEndPoints = []models.IpEndPoint{endpoint}
	profile.NfServices = []models.NFService{service}
	profile.SetNfServiceList(map[string]models.NFService{ServiceInstanceID: service})

	lmfInfo := models.LmfInfo{
		ServingAccessTypes: []models.AccessType{models.ACCESSTYPE__3_GPP_ACCESS},
		ServingAnNodeTypes: []models.AnNodeType{models.ANNODETYPE_GNB},
		ServingRatTypes:    []models.RatType{models.RATTYPE_NR},
		SupportedGADShapes: SupportedGADShapes,
	}
	lmfInfo.SetLmfId(c.LmfID)
	profile.SetLmfInfo(lmfInfo)
	return profile
}

func notificationSubscriptions(apiRoot string) []models.DefaultNotificationSubscription {
	lpp := models.N1MESSAGECLASS_LPP
	nrppa := models.N2INFORMATIONCLASS_NRPPA
	return []models.DefaultNotificationSubscription{
		{NotificationType: models.NOTIFICATIONTYPE_N1_MESSAGES, CallbackUri: apiRoot + N1NotifyPath, N1MessageClass: &lpp},
		{NotificationType: models.NOTIFICATIONTYPE_N2_INFORMATION, CallbackUri: apiRoot + N2NotifyPath, N2InformationClass: &nrppa},
	}
}

// Client talks to the NRF.
type Client struct {
	cfg  *config.Config
	http *http.Client
	log  *slog.Logger

	mu        sync.Mutex
	amfRoots  map[string]cachedRoot // AMF NF instance ID -> namf-comm apiRoot
	heartbeat time.Duration
}

type cachedRoot struct {
	apiRoot string
	expiry  time.Time
}

// amfCacheTTL bounds the reuse of a discovered AMF address.
const amfCacheTTL = 5 * time.Minute

// NewClient returns an NRF client.
func NewClient(c *config.Config, httpClient *http.Client, log *slog.Logger) *Client {
	return &Client{
		cfg: c, http: httpClient, log: log,
		amfRoots:  map[string]cachedRoot{},
		heartbeat: time.Duration(c.HeartbeatSeconds) * time.Second,
	}
}

func (c *Client) instanceURI() string {
	return c.cfg.NrfURI + "/nnrf-nfm/v1/nf-instances/" + c.cfg.NfInstanceID
}

// Register sends NFRegister (TS 29.510 clause 5.2.2.2) and keeps the
// heartbeat timer the NRF answers with.
func (c *Client) Register(ctx context.Context) error {
	body, err := sbi.Marshal(Profile(c.cfg))
	if err != nil {
		return err
	}
	var answer struct {
		HeartBeatTimer int32 `json:"heartBeatTimer"`
	}
	if err := sbi.Do(ctx, c.http, http.MethodPut, c.instanceURI(), sbi.ContentJSON, body, &answer); err != nil {
		return fmt.Errorf("NFRegister: %w", err)
	}
	if answer.HeartBeatTimer > 0 {
		c.mu.Lock()
		c.heartbeat = time.Duration(answer.HeartBeatTimer) * time.Second
		c.mu.Unlock()
	}
	return nil
}

// Heartbeat sends NFUpdate with the nfStatus patch used as heartbeat
// (TS 29.510 clause 5.2.2.3.2).
func (c *Client) Heartbeat(ctx context.Context) error {
	patch, err := json.Marshal([]map[string]any{{"op": "replace", "path": "/nfStatus", "value": models.NFSTATUS_REGISTERED}})
	if err != nil {
		return err
	}
	return sbi.Do(ctx, c.http, http.MethodPatch, c.instanceURI(), sbi.ContentPatchJSON, patch, nil)
}

// Deregister sends NFDeregister (TS 29.510 clause 5.2.2.4).
func (c *Client) Deregister(ctx context.Context) error {
	return sbi.Do(ctx, c.http, http.MethodDelete, c.instanceURI(), "", nil, nil)
}

// Run registers, then heartbeats until ctx ends, then deregisters. A
// heartbeat answered with 404 means the NRF lost the profile, so the LMF
// registers again.
func (c *Client) Run(ctx context.Context) {
	retry := 5 * time.Second
	for {
		err := c.Register(ctx)
		if err == nil {
			c.log.Info("registered in NRF", "nfInstanceId", c.cfg.NfInstanceID, "lmfId", c.cfg.LmfID)
			break
		}
		c.log.Warn("NRF registration failed, will retry", "err", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(retry):
		}
	}
	for {
		c.mu.Lock()
		wait := c.heartbeat
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			if err := c.Deregister(stop); err != nil {
				c.log.Warn("NRF deregistration failed", "err", err)
			} else {
				c.log.Info("deregistered from NRF")
			}
			cancel()
			return
		case <-time.After(wait):
		}
		err := c.Heartbeat(ctx)
		var remote *sbi.RemoteError
		switch {
		case err == nil:
		case errors.As(err, &remote):
			// TS 29.510 5.2.2.3.2 answers 404 for an unknown instance; TossiCore
			// NRFs answer 500. Either way the profile may be gone (another pod
			// with this instance ID deregistered it), and NFRegister with PUT
			// is safe to repeat.
			c.log.Warn("NRF rejected the heartbeat, registering again", "err", err)
			if regErr := c.Register(ctx); regErr != nil {
				c.log.Warn("NRF registration failed", "err", regErr)
			}
		default:
			c.log.Warn("NRF heartbeat failed", "err", err)
		}
	}
}

// AmfApiRoot returns the apiRoot of the namf-comm service of an AMF
// instance, found through NFDiscover (TS 29.510 clause 5.3.2.2).
func (c *Client) AmfApiRoot(ctx context.Context, amfInstanceID string) (string, error) {
	c.mu.Lock()
	cached, ok := c.amfRoots[amfInstanceID]
	c.mu.Unlock()
	if ok && time.Now().Before(cached.expiry) {
		return cached.apiRoot, nil
	}
	query := url.Values{}
	query.Set("target-nf-type", string(models.NFTYPE_AMF))
	query.Set("requester-nf-type", string(models.NFTYPE_LMF))
	query.Set("target-nf-instance-id", amfInstanceID)
	query.Set("service-names", string(models.SERVICENAME_NAMF_COMM))
	query.Set("requester-nf-instance-id", c.cfg.NfInstanceID)
	var result models.SearchResult
	uri := c.cfg.NrfURI + "/nnrf-disc/v1/nf-instances?" + query.Encode()
	if err := sbi.Do(ctx, c.http, http.MethodGet, uri, "", nil, &result); err != nil {
		return "", fmt.Errorf("discover AMF %s: %w", amfInstanceID, err)
	}
	for _, profile := range result.NfInstances {
		if profile.NfInstanceId != amfInstanceID {
			continue
		}
		if root := ServiceApiRoot(profile, models.SERVICENAME_NAMF_COMM); root != "" {
			c.mu.Lock()
			c.amfRoots[amfInstanceID] = cachedRoot{apiRoot: root, expiry: time.Now().Add(amfCacheTTL)}
			c.mu.Unlock()
			return root, nil
		}
	}
	return "", fmt.Errorf("AMF %s offering namf-comm not found in NRF", amfInstanceID)
}

// ForgetAmf drops a cached AMF address, e.g. after a connection failure.
func (c *Client) ForgetAmf(amfInstanceID string) {
	c.mu.Lock()
	delete(c.amfRoots, amfInstanceID)
	c.mu.Unlock()
}

// ServiceApiRoot builds the apiRoot of a service from an NF profile (TS
// 29.501 clause 4.4.1): scheme, authority (service FQDN, NF FQDN, endpoint
// address or NF address), port and apiPrefix.
func ServiceApiRoot(profile models.NFProfileDiscovery, name models.ServiceName) string {
	services := make([]models.NFService, 0, len(profile.GetNfServiceList())+len(profile.NfServices))
	for _, s := range profile.GetNfServiceList() {
		services = append(services, s)
	}
	services = append(services, profile.NfServices...)
	for _, s := range services {
		if s.ServiceName != name || s.NfServiceStatus != models.NFSERVICESTATUS_REGISTERED {
			continue
		}
		var host string
		var port int32
		if len(s.IpEndPoints) > 0 {
			port = s.IpEndPoints[0].GetPort()
		}
		switch {
		case s.GetFqdn() != "":
			host = s.GetFqdn()
		case profile.GetFqdn() != "":
			host = profile.GetFqdn()
		case len(s.IpEndPoints) > 0 && s.IpEndPoints[0].GetIpv4Address() != "":
			host = s.IpEndPoints[0].GetIpv4Address()
		case len(s.IpEndPoints) > 0 && s.IpEndPoints[0].GetIpv6Address() != "":
			host = s.IpEndPoints[0].GetIpv6Address()
		case len(profile.Ipv4Addresses) > 0:
			host = profile.Ipv4Addresses[0]
		case len(profile.Ipv6Addresses) > 0:
			host = profile.Ipv6Addresses[0]
		default:
			continue
		}
		if root := absoluteApiPrefix(s.GetApiPrefix()); root != "" {
			return root
		}
		scheme := string(s.Scheme)
		if scheme == "" {
			scheme = "http"
		}
		if port == 0 {
			port = 80
			if scheme == "https" {
				port = 443
			}
		}
		return scheme + "://" + net.JoinHostPort(host, strconv.Itoa(int(port))) + s.GetApiPrefix()
	}
	return ""
}

// absoluteApiPrefix returns apiPrefix when it is an absolute http(s) URI.
// TS 29.510 clause 6.1.6.2.3 defines apiPrefix as path segments of {apiRoot},
// but TossiCore NFs register their whole apiRoot there
// ("https://amf:29518"); such a value is taken as the apiRoot.
func absoluteApiPrefix(prefix string) string {
	u, err := url.Parse(prefix)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return strings.TrimSuffix(prefix, "/")
}
