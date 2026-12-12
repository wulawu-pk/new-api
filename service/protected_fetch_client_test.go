package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type staticSSRFResolver map[string][]net.IPAddr

func (r staticSSRFResolver) LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error) {
	if ips, ok := r[host]; ok {
		return ips, nil
	}
	return nil, fmt.Errorf("unexpected lookup for %s", host)
}

func staticProtection(protection *common.SSRFProtection) func() (*common.SSRFProtection, bool, error) {
	return func() (*common.SSRFProtection, bool, error) {
		return protection, true, nil
	}
}

func testConn(t *testing.T) net.Conn {
	t.Helper()
	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() {
		clientConn.Close()
		serverConn.Close()
	})
	return clientConn
}

func configureSSRFTestFetchSetting(t *testing.T) {
	t.Helper()
	fetchSetting := system_setting.GetFetchSetting()
	original := *fetchSetting
	t.Cleanup(func() {
		*fetchSetting = original
	})

	fetchSetting.EnableSSRFProtection = true
	fetchSetting.AllowPrivateIp = false
	fetchSetting.DomainFilterMode = false
	fetchSetting.IpFilterMode = false
	fetchSetting.DomainList = nil
	fetchSetting.IpList = nil
	fetchSetting.AllowedPorts = []string{"80", "443"}
	fetchSetting.ApplyIPFilterForDomain = true
}

func mustParseURL(t *testing.T, rawURL string) *url.URL {
	t.Helper()
	parsedURL, err := url.Parse(rawURL)
	require.NoError(t, err)
	return parsedURL
}

func TestMediaFetchInboundCancellation(t *testing.T) {
	configureSSRFTestFetchSetting(t)
	originalClient, originalWorker := mediaFetchHTTPClient, system_setting.WorkerUrl
	t.Cleanup(func() {
		mediaFetchHTTPClient, system_setting.WorkerUrl = originalClient, originalWorker
	})
	system_setting.WorkerUrl = ""
	system_setting.GetFetchSetting().AllowPrivateIp = true
	system_setting.GetFetchSetting().AllowedPorts = nil
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
			return
		case <-time.After(time.Second):
			w.Header().Set("Content-Type", "image/jpeg")
		}
	}))
	defer server.Close()
	mediaFetchHTTPClient = newProtectedFetchHTTPClientWithProxy(nil,
		func(ctx context.Context, network, address string) (net.Conn, error) {

			return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
		}, nil, func(*http.Request) (*url.URL, error) { return nil, nil })
	defer mediaFetchHTTPClient.CloseIdleConnections()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
	go func() {
		<-started
		cancel()
	}()

	_, err := GetFileTypeFromUrl(c, server.URL+"/media")
	require.ErrorIs(t, err, context.Canceled)
}

type cancelOnReadBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (body *cancelOnReadBody) Read(p []byte) (int, error) {
	body.cancel()
	return body.ReadCloser.Read(p)
}

type cancelOnBodyReadTransport struct {
	http.RoundTripper
	cancel context.CancelFunc
}

func (transport cancelOnBodyReadTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	response, err := transport.RoundTripper.RoundTrip(req)
	if err == nil {
		response.Body = &cancelOnReadBody{ReadCloser: response.Body, cancel: transport.cancel}
	}
	return response, err
}

func TestMediaFetchBodyCancellation(t *testing.T) {
	for _, worker := range []bool{false, true} {
		for _, mime := range []bool{false, true} {
			t.Run(fmt.Sprintf("worker=%t/mime=%t", worker, mime), func(t *testing.T) {
				configureSSRFTestFetchSetting(t)
				fetch := system_setting.GetFetchSetting()
				fetch.AllowPrivateIp, fetch.AllowedPorts = true, nil
				originalMedia, originalWorkerClient := mediaFetchHTTPClient, mediaWorkerHTTPClient
				originalWorker, originalAllow := system_setting.WorkerUrl, system_setting.WorkerAllowHttpImageRequestEnabled
				t.Cleanup(func() {
					mediaFetchHTTPClient, mediaWorkerHTTPClient = originalMedia, originalWorkerClient
					system_setting.WorkerUrl, system_setting.WorkerAllowHttpImageRequestEnabled = originalWorker, originalAllow
				})
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/octet-stream")
					w.WriteHeader(http.StatusOK)
					w.(http.Flusher).Flush()

					select {
					case <-r.Context().Done():
					case <-time.After(time.Second):
					}
				}))
				defer server.Close()
				mediaFetchHTTPClient = newProtectedFetchHTTPClientWithProxy(nil,
					func(ctx context.Context, network, address string) (net.Conn, error) {
						return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
					}, nil, func(*http.Request) (*url.URL, error) { return nil, nil })
				defer mediaFetchHTTPClient.CloseIdleConnections()
				mediaWorkerHTTPClient = server.Client()
				system_setting.WorkerUrl = ""
				if worker {
					system_setting.WorkerUrl = server.URL
					system_setting.WorkerAllowHttpImageRequestEnabled = true
				}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
				mediaFetchHTTPClient.Transport = cancelOnBodyReadTransport{mediaFetchHTTPClient.Transport, cancel}
				mediaWorkerHTTPClient.Transport = cancelOnBodyReadTransport{mediaWorkerHTTPClient.Transport, cancel}
				var err error
				if mime {
					_, err = GetFileTypeFromUrl(c, server.URL+"/media")
				} else {
					_, err = loadFromURL(c, server.URL+"/media")
				}
				require.ErrorIs(t, err, context.Canceled)
			})
		}
	}
}

func TestMediaFetchTimeouts(t *testing.T) {
	for _, worker := range []bool{false, true} {
		for _, slowBody := range []bool{false, true} {
			t.Run(fmt.Sprintf("worker=%t/slowBody=%t", worker, slowBody), func(t *testing.T) {
				configureSSRFTestFetchSetting(t)
				fetch := system_setting.GetFetchSetting()
				fetch.AllowPrivateIp, fetch.AllowedPorts = true, nil
				originalMedia, originalWorkerClient := mediaFetchHTTPClient, mediaWorkerHTTPClient
				originalWorker, originalAllow := system_setting.WorkerUrl, system_setting.WorkerAllowHttpImageRequestEnabled
				originalTimeout := common.MediaFetchTimeout
				t.Cleanup(func() {
					mediaFetchHTTPClient, mediaWorkerHTTPClient = originalMedia, originalWorkerClient
					system_setting.WorkerUrl, system_setting.WorkerAllowHttpImageRequestEnabled = originalWorker, originalAllow
					common.MediaFetchTimeout = originalTimeout
				})
				common.MediaFetchTimeout = 1
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if slowBody {
						_, _ = io.Copy(io.Discard, r.Body)
						w.WriteHeader(http.StatusOK)
						w.(http.Flusher).Flush()
					}
					select {
					case <-r.Context().Done():
					case <-time.After(3 * time.Second):
					}
				}))
				defer server.Close()
				mediaFetchHTTPClient = newProtectedFetchHTTPClientWithProxy(nil,
					func(ctx context.Context, network, address string) (net.Conn, error) {
						return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
					}, nil, func(*http.Request) (*url.URL, error) { return nil, nil })
				defer mediaFetchHTTPClient.CloseIdleConnections()
				mediaFetchHTTPClient.Transport.(*ssrfProtectedRoundTripper).responseHeaderTimeout = 50 * time.Millisecond
				workerTransport := http.DefaultTransport.(*http.Transport).Clone()
				workerTransport.ResponseHeaderTimeout = 50 * time.Millisecond
				mediaWorkerHTTPClient = &http.Client{Transport: workerTransport}
				defer mediaWorkerHTTPClient.CloseIdleConnections()
				system_setting.WorkerUrl = ""
				if worker {
					system_setting.WorkerUrl = server.URL
					system_setting.WorkerAllowHttpImageRequestEnabled = true
				}
				start := time.Now()
				response, err := DoDownloadRequest(server.URL + "/media")
				if slowBody {
					require.NoError(t, err)
					defer response.Body.Close()
					_, err = io.ReadAll(response.Body)
					require.ErrorIs(t, err, context.DeadlineExceeded)
				} else {
					require.ErrorContains(t, err, "timeout awaiting response headers")
				}
				require.Less(t, time.Since(start), 2*time.Second)
			})
		}
	}
}

func TestMediaFetchPolicyAndBodyLifetime(t *testing.T) {
	cases := []struct {
		name                  string
		total, header, relay  int
		wantTotal, wantHeader time.Duration
	}{
		{"defaults", 120, 30, 0, 120 * time.Second, 30 * time.Second},
		{"overrides", 5, 2, 0, 5 * time.Second, 2 * time.Second},
		{"zero", 0, 0, 0, 120 * time.Second, 30 * time.Second},
		{"negative", -1, -1, -1, 120 * time.Second, 30 * time.Second},
		{"overflow", maxTimeoutSeconds + 1, maxTimeoutSeconds + 1, 0, 120 * time.Second, 30 * time.Second},
		{"shorter_relay", 5, 2, 1, time.Second, 2 * time.Second},
		{"longer_relay", 5, 2, 10, 5 * time.Second, 2 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			configureSSRFTestFetchSetting(t)
			fetch := system_setting.GetFetchSetting()
			fetch.AllowPrivateIp, fetch.AllowedPorts = true, nil
			originalTotal, originalHeader, originalRelay := common.MediaFetchTimeout, common.MediaFetchHeaderTimeout, common.RelayTimeout
			originalClient, originalProtected := httpClient, ssrfProtectedHTTPClient
			originalMedia, originalMediaWorker := mediaFetchHTTPClient, mediaWorkerHTTPClient
			originalWorker := system_setting.WorkerUrl
			t.Cleanup(func() {
				httpClient.CloseIdleConnections()
				ssrfProtectedHTTPClient.CloseIdleConnections()
				mediaFetchHTTPClient.CloseIdleConnections()
				mediaWorkerHTTPClient.CloseIdleConnections()
				common.MediaFetchTimeout, common.MediaFetchHeaderTimeout, common.RelayTimeout = originalTotal, originalHeader, originalRelay
				httpClient, ssrfProtectedHTTPClient = originalClient, originalProtected
				mediaFetchHTTPClient, mediaWorkerHTTPClient = originalMedia, originalMediaWorker
				system_setting.WorkerUrl = originalWorker
				ResetProxyClientCache()
			})
			common.MediaFetchTimeout, common.MediaFetchHeaderTimeout, common.RelayTimeout = tc.total, tc.header, tc.relay
			system_setting.WorkerUrl = ""
			InitHttpClient()
			require.Equal(t, tc.wantTotal, mediaFetchHTTPClient.Timeout)
			require.Equal(t, tc.wantTotal, mediaWorkerHTTPClient.Timeout)
			require.Zero(t, ssrfProtectedHTTPClient.Transport.(*ssrfProtectedRoundTripper).transportFor(nil).ResponseHeaderTimeout)
			require.Equal(t, time.Duration(tc.relay)*time.Second, GetSSRFProtectedHTTPClient().Timeout)
			require.Equal(t, tc.wantHeader, mediaWorkerHTTPClient.Transport.(*http.Transport).ResponseHeaderTimeout)
			transport := mediaFetchHTTPClient.Transport.(*ssrfProtectedRoundTripper)
			require.Equal(t, tc.wantHeader, transport.transportFor(nil).ResponseHeaderTimeout)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, "media")
			}))
			defer server.Close()
			// Inject the local dial target while preserving the protected transport.
			transport.transportFor(nil).DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
			}
			transport.proxy = func(*http.Request) (*url.URL, error) { return nil, nil }
			response, err := DoDownloadRequest(server.URL)
			require.NoError(t, err)
			defer response.Body.Close()
			deadline, ok := response.Request.Context().Deadline()
			require.True(t, ok)
			require.WithinDuration(t, time.Now().Add(tc.wantTotal), deadline, time.Second)
			require.NoError(t, response.Request.Context().Err())
			data, err := io.ReadAll(response.Body)
			require.NoError(t, err)
			require.Equal(t, "media", string(data))
			require.NoError(t, response.Body.Close())
			require.ErrorIs(t, response.Request.Context().Err(), context.Canceled)
		})
	}
}

func TestWorkerRequestKeepsGeneralClientPolicy(t *testing.T) {
	configureSSRFTestFetchSetting(t)
	fetch := system_setting.GetFetchSetting()
	fetch.AllowPrivateIp, fetch.AllowedPorts = true, nil
	originalClient, originalMedia := httpClient, mediaWorkerHTTPClient
	originalWorker, originalAllow := system_setting.WorkerUrl, system_setting.WorkerAllowHttpImageRequestEnabled
	t.Cleanup(func() {
		httpClient, mediaWorkerHTTPClient = originalClient, originalMedia
		system_setting.WorkerUrl, system_setting.WorkerAllowHttpImageRequestEnabled = originalWorker, originalAllow
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, "notification")
	}))
	defer server.Close()
	httpClient = server.Client()
	mediaWorkerHTTPClient = &http.Client{Timeout: time.Nanosecond}
	system_setting.WorkerUrl, system_setting.WorkerAllowHttpImageRequestEnabled = server.URL, true
	response, err := DoWorkerRequest(&WorkerRequest{URL: server.URL, Method: http.MethodPost})
	require.NoError(t, err)
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.Equal(t, "notification", string(data))
}

func TestProtectedFetchDialerRejectsPrivateReboundAddress(t *testing.T) {
	dialer := &protectedFetchDialer{
		resolver: staticSSRFResolver{
			"safe.example": {{IP: net.ParseIP("127.0.0.1")}},
		},
		dialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			t.Fatalf("dialContext should not be called for blocked address %s", address)
			return nil, nil
		},
		getProtection: staticProtection(&common.SSRFProtection{
			AllowPrivateIp:         false,
			DomainFilterMode:       false,
			IpFilterMode:           false,
			ApplyIPFilterForDomain: true,
		}),
	}

	conn, err := dialer.DialContext(context.Background(), "tcp", "safe.example:80")

	require.Error(t, err)
	require.Nil(t, conn)
	require.Contains(t, err.Error(), "private IP address not allowed")
}

func TestProtectedFetchDialerRejectsMixedResolvedIPs(t *testing.T) {
	var dialed []string
	dialer := &protectedFetchDialer{
		resolver: staticSSRFResolver{
			"safe.example": {
				{IP: net.ParseIP("10.0.0.1")},
				{IP: net.ParseIP("8.8.8.8")},
			},
		},
		dialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			dialed = append(dialed, address)
			return testConn(t), nil
		},
		getProtection: staticProtection(&common.SSRFProtection{
			AllowPrivateIp:         false,
			DomainFilterMode:       false,
			IpFilterMode:           false,
			ApplyIPFilterForDomain: true,
		}),
	}

	conn, err := dialer.DialContext(context.Background(), "tcp", "safe.example:443")
	require.Error(t, err)
	require.Nil(t, conn)

	require.Empty(t, dialed)
	require.Contains(t, err.Error(), "private IP address not allowed")
}

func TestProtectedFetchDialerDialsWhenAllResolvedIPsAllowed(t *testing.T) {
	var dialed []string
	dialer := &protectedFetchDialer{
		resolver: staticSSRFResolver{
			"safe.example": {
				{IP: net.ParseIP("8.8.8.8")},
				{IP: net.ParseIP("1.1.1.1")},
			},
		},
		dialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			dialed = append(dialed, address)
			return testConn(t), nil
		},
		getProtection: staticProtection(&common.SSRFProtection{
			AllowPrivateIp:         false,
			DomainFilterMode:       false,
			IpFilterMode:           false,
			ApplyIPFilterForDomain: true,
		}),
	}

	conn, err := dialer.DialContext(context.Background(), "tcp", "safe.example:443")
	require.NoError(t, err)
	require.NotNil(t, conn)

	require.Equal(t, []string{"8.8.8.8:443"}, dialed)
}

func TestProtectedFetchDialerAllowsPrivateIPWhenWhitelisted(t *testing.T) {
	var dialed []string
	dialer := &protectedFetchDialer{
		resolver: staticSSRFResolver{
			"internal.example": {{IP: net.ParseIP("10.1.2.3")}},
		},
		dialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			dialed = append(dialed, address)
			return testConn(t), nil
		},
		getProtection: staticProtection(&common.SSRFProtection{
			AllowPrivateIp:         true,
			DomainFilterMode:       false,
			IpFilterMode:           true,
			IpList:                 []string{"10.0.0.0/8"},
			ApplyIPFilterForDomain: true,
		}),
	}

	conn, err := dialer.DialContext(context.Background(), "tcp", "internal.example:80")
	require.NoError(t, err)
	require.NotNil(t, conn)

	require.Equal(t, []string{"10.1.2.3:80"}, dialed)
}

func TestProtectedFetchDialerSkipsResolvedIPCheckWhenDisabled(t *testing.T) {
	var dialed []string
	dialer := &protectedFetchDialer{
		resolver: staticSSRFResolver{},
		dialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			dialed = append(dialed, address)
			return testConn(t), nil
		},
		getProtection: staticProtection(&common.SSRFProtection{
			AllowPrivateIp:         false,
			DomainFilterMode:       false,
			IpFilterMode:           false,
			ApplyIPFilterForDomain: false,
		}),
	}

	conn, err := dialer.DialContext(context.Background(), "tcp", "safe.example:80")
	require.NoError(t, err)
	require.NotNil(t, conn)

	require.Equal(t, []string{"safe.example:80"}, dialed)
}

func TestGetSSRFProtectedHTTPClientFallsBackToDefaultClientWhenProtectionDisabled(t *testing.T) {
	fetchSetting := system_setting.GetFetchSetting()
	originalFetchSetting := *fetchSetting
	originalHTTPClient := httpClient
	originalProtectedClient := ssrfProtectedHTTPClient
	t.Cleanup(func() {
		*fetchSetting = originalFetchSetting
		httpClient = originalHTTPClient
		ssrfProtectedHTTPClient = originalProtectedClient
	})

	fetchSetting.EnableSSRFProtection = false
	expected := &http.Client{}
	httpClient = expected
	ssrfProtectedHTTPClient = &http.Client{}

	require.Same(t, expected, GetSSRFProtectedHTTPClient())
}

func TestProtectedFetchRoundTripperUsesConfiguredProxy(t *testing.T) {
	configureSSRFTestFetchSetting(t)
	proxyURL := mustParseURL(t, "http://127.0.0.1:3128")
	var dialed []string
	client := newProtectedFetchHTTPClientWithProxy(
		staticSSRFResolver{},
		func(ctx context.Context, network, address string) (net.Conn, error) {
			dialed = append(dialed, address)
			return nil, errors.New("stop after proxy dial")
		},
		staticProtection(&common.SSRFProtection{
			AllowPrivateIp:         false,
			DomainFilterMode:       false,
			IpFilterMode:           false,
			ApplyIPFilterForDomain: true,
		}),
		func(req *http.Request) (*url.URL, error) {
			return proxyURL, nil
		},
	)
	req, err := http.NewRequest(http.MethodGet, "http://93.184.216.34/resource", nil)
	require.NoError(t, err)

	resp, err := client.Do(req)
	require.Error(t, err)
	require.Nil(t, resp)
	require.Equal(t, []string{"127.0.0.1:3128"}, dialed)
}

func TestProtectedFetchRoundTripperRejectsPrivateTargetBeforeProxy(t *testing.T) {
	configureSSRFTestFetchSetting(t)
	proxyURL := mustParseURL(t, "http://127.0.0.1:3128")
	var dialed []string
	client := newProtectedFetchHTTPClientWithProxy(
		staticSSRFResolver{},
		func(ctx context.Context, network, address string) (net.Conn, error) {
			dialed = append(dialed, address)
			return nil, errors.New("proxy should not be dialed")
		},
		staticProtection(&common.SSRFProtection{
			AllowPrivateIp:         false,
			DomainFilterMode:       false,
			IpFilterMode:           false,
			ApplyIPFilterForDomain: true,
		}),
		func(req *http.Request) (*url.URL, error) {
			return proxyURL, nil
		},
	)
	req, err := http.NewRequest(http.MethodGet, "http://localhost/resource", nil)
	require.NoError(t, err)

	resp, err := client.Do(req)
	require.Error(t, err)
	require.Nil(t, resp)
	require.Contains(t, err.Error(), "private IP address not allowed")
	require.Empty(t, dialed)
}

func TestProtectedFetchRoundTripperNoProxyUsesProtectedDialer(t *testing.T) {
	configureSSRFTestFetchSetting(t)
	var dialed []string
	client := newProtectedFetchHTTPClientWithProxy(
		staticSSRFResolver{},
		func(ctx context.Context, network, address string) (net.Conn, error) {
			dialed = append(dialed, address)
			return nil, errors.New("unexpected direct dial")
		},
		staticProtection(&common.SSRFProtection{
			AllowPrivateIp:         false,
			DomainFilterMode:       false,
			IpFilterMode:           false,
			ApplyIPFilterForDomain: true,
		}),
		func(req *http.Request) (*url.URL, error) {
			return nil, nil
		},
	)
	req, err := http.NewRequest(http.MethodGet, "http://127.0.0.1/resource", nil)
	require.NoError(t, err)

	resp, err := client.Do(req)
	require.Error(t, err)
	require.Nil(t, resp)
	require.Contains(t, err.Error(), "private IP address not allowed")
	require.Empty(t, dialed)
}

func TestProtectedFetchRoundTripperReusesTransportPerProxy(t *testing.T) {
	client := newProtectedFetchHTTPClientWithDialer(nil, nil, nil)
	roundTripper, ok := client.Transport.(*ssrfProtectedRoundTripper)
	require.True(t, ok)

	direct := roundTripper.transportFor(nil)
	directAgain := roundTripper.transportFor(nil)
	proxied := roundTripper.transportFor(mustParseURL(t, "http://127.0.0.1:3128"))

	require.Same(t, direct, directAgain)
	require.NotSame(t, direct, proxied)
	require.True(t, direct.ForceAttemptHTTP2)
	require.False(t, direct.DisableKeepAlives)
}
