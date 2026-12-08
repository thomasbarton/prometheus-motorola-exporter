package gather

import (
	"bytes"
	"crypto/hmac"
	"crypto/md5"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/thomasbarton/prometheus-motorola-exporter/pkg/hnap"
)

const hSOAPAction = "SOAPAction"
const hHNAPAuth = "HNAP_AUTH"

type Gatherer struct {
	username string
	password string

	endpoint *url.URL

	mu         *sync.RWMutex
	privateKey []byte
	client     *http.Client

	// EventLog adds GetMotoStatusLog to every collection. Nothing reads its
	// response; it is there because it always was.
	EventLog bool
}

func New(endpoint *url.URL, username, password string) (*Gatherer, error) {
	return &Gatherer{
		username: username,
		password: password,
		endpoint: endpoint,

		mu: &sync.RWMutex{},

		EventLog: true,

		client: &http.Client{
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
			Jar: func() http.CookieJar { j, _ := cookiejar.New(nil); return j }(),
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					InsecureSkipVerify: true,
				},
				// The MB8600/MB8611 embedded HTTP server does not reliably
				// support keep-alive across requests: reusing a pooled
				// connection for a second request returns EOF, which the
				// modem's login flow then reports as an invalid login
				// attempt (see jahkeup/prometheus-moto-exporter#32). Forcing
				// a fresh TCP connection per request avoids reusing a
				// connection the modem has already closed on its end, and
				// gets us the same effect as restarting the process between
				// requests without actually doing that.
				DisableKeepAlives: true,
			},
			Timeout: time.Second * 45,
		},
	}, nil
}

func (g *Gatherer) Login() error {
	const (
		loginAction = "Login"
		loginURI    = "http://purenetworks.com/HNAP1/Login"
	)

	log := logrus.WithField("action", "login")

	// Reset session state before requesting a new challenge. A long-running
	// process reuses this Gatherer (and its cookie jar) across many Login()
	// calls; if a prior login's uid/PrivateKey cookies are still attached
	// when we ask for a new challenge, the modem appears to choke on the
	// request and closes the connection (surfaces as an EOF), which then
	// gets treated as a failed login. A brand new process never has this
	// problem since it only ever performs one Login() with an empty jar -
	// so we replicate that "always empty jar" starting condition on every
	// Login() call, not just process startup.
	jar, err := cookiejar.New(nil)
	if err != nil {
		return err
	}
	g.mu.Lock()
	g.client.Jar = jar
	g.privateKey = nil
	g.mu.Unlock()

	// 1. Request challenge, uid, and public key from endpoint. We have to use a
	// valid username to be given a login challenge.

	challenge := map[string]interface{}{
		// Wrap the message in the HNAP action name.
		"Login": map[string]string{
			"Action":   "request",
			"Username": g.username,
		},
	}
	data, err := json.Marshal(challenge)
	if err != nil {
		return err
	}

	req, err := http.NewRequest(http.MethodPost, g.endpoint.String(), bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Add(hSOAPAction, loginURI)
	req.Header.Add("Content-Type", "application/json")
	req.Header.Add("Accept", "application/json")

	log.Debug("requesting challenge")
	challengeResp, err := g.client.Do(req)
	if err != nil {
		logrus.WithError(err).Error("unable to request challenge")
		return err
	}
	// Close the body when Login returns. Until a body is closed or read to
	// EOF, net/http keeps its connection open. The JSON decoder below stops
	// at the end of the JSON value and does not always read to EOF, so this
	// connection stayed open once per login.
	defer challengeResp.Body.Close()
	if challengeResp.StatusCode != http.StatusOK {
		return fmt.Errorf("challenge request returned HTTP %d", challengeResp.StatusCode)
	}
	log.Debug("accepting challenge")

	hnapResponse := struct {
		LoginResponse struct {
			Challenge string
			PublicKey string
			// Should be held onto by the shared session.
			Cookie      string
			LoginResult string
		}
	}{}

	err = json.NewDecoder(challengeResp.Body).Decode(&hnapResponse)
	if err != nil {
		return err
	}
	if hnapResponse.LoginResponse.Challenge == "" || hnapResponse.LoginResponse.PublicKey == "" {
		return fmt.Errorf("no login challenge in the response (LoginResult %q)", hnapResponse.LoginResponse.LoginResult)
	}
	log.WithFields(logrus.Fields{
		"challenge": hnapResponse.LoginResponse.Challenge,
		"uid":       hnapResponse.LoginResponse.Cookie,
	}).Trace("computing response")

	// 2. Compute challenge response by making its "private key". We'll use it
	// to submit a login challenge response to complete the login-flow.

	privateKey, err := digest(hnapResponse.LoginResponse.Challenge, []byte(hnapResponse.LoginResponse.PublicKey+g.password))
	if err != nil {
		return err
	}

	passKey, err := digest(hnapResponse.LoginResponse.Challenge, privateKey)
	if err != nil {
		return err
	}

	uidCookie := &http.Cookie{
		Name:  "uid",
		Value: string(hnapResponse.LoginResponse.Cookie),
	}
	pkCookie := &http.Cookie{
		Name:  "PrivateKey",
		Value: string(privateKey),
	}

	// 3. Submit response to challenge to complete the login.

	login := map[string]interface{}{
		"Login": map[string]string{
			"Action":        "login",
			"Username":      g.username,
			"LoginPassword": string(passKey),
		},
	}

	data, err = json.Marshal(login)
	if err != nil {
		return err
	}

	req, err = g.requestWithKey(loginAction, loginURI, bytes.NewReader(data), privateKey)
	if err != nil {
		return err
	}

	req.AddCookie(uidCookie)
	req.AddCookie(pkCookie)

	log.Debug("submitting response")
	loginResp, err := g.client.Do(req)
	if err != nil {
		log.WithError(err).Error("unable to login")
		return err
	}
	var loginResult struct {
		LoginResponse struct {
			LoginResult string
		}
	}
	decodeErr := json.NewDecoder(io.LimitReader(loginResp.Body, 1<<16)).Decode(&loginResult)
	loginResp.Body.Close()
	result := loginResult.LoginResponse.LoginResult

	log.WithFields(logrus.Fields{
		"action":      loginURI,
		"action.call": "login",
		"status":      loginResp.StatusCode,
		"result":      result,
	}).Debug("response sent")

	if loginResp.StatusCode != http.StatusOK {
		return fmt.Errorf("challenge response rejected: HTTP %d", loginResp.StatusCode)
	}
	// The modem can answer 200 with a LoginResult of FAILED, and the data
	// request would then fail in a way that doesn't say why. Only an explicit
	// result other than OK fails here: a missing one is let through, as before.
	switch {
	case decodeErr != nil || result == "":
		log.WithError(decodeErr).Debug("no LoginResult in the login response")
	case !strings.EqualFold(result, "OK") && !strings.EqualFold(result, "success"):
		return fmt.Errorf("login rejected: LoginResult %q", result)
	}

	// Update client to use our new session

	log.Trace("updating gatherer HTTP client")
	// Acquire lock to modify the underlying client data.
	g.mu.Lock()
	{
		// Record the Private Key that's for this login.
		g.privateKey = privateKey
		g.client.Jar.SetCookies(g.endpoint, []*http.Cookie{uidCookie, pkCookie})
	}
	g.mu.Unlock()
	log.Trace("gatherer configured with new login session")

	return nil
}

func (g *Gatherer) Gather() (*Collection, error) {
	const actionName = hnap.GetMultipleHNAPs
	const actionURI = "http://purenetworks.com/HNAP1/" + actionName

	log := logrus.WithField("action", actionURI)

	actions := []string{
		hnap.GetHomeAddress,
		hnap.GetHomeConnection,
		hnap.GetMotoLagStatus,
		hnap.GetMotoStatusConnectionInfo,
		hnap.GetMotoStatusDownstreamChannelInfo,
		hnap.GetMotoStatusSoftware,
		hnap.GetMotoStatusStartupSequence,
		hnap.GetMotoStatusUpstreamChannelInfo,
	}
	if g.EventLog {
		actions = append(actions, hnap.GetMotoStatusLog)
	}
	data, err := json.Marshal(hnap.GetMultipleRequestData(actions...))
	if err != nil {
		return nil, err
	}

	g.mu.RLock()
	unlock := unlockGuarded(g.mu.RLocker())
	defer unlock()

	req, err := g.request(actionName, actionURI, bytes.NewReader(data))
	if err != nil {
		log.Error("unable to prepare request")
		return nil, err
	}
	resp, err := g.client.Do(req)
	if err != nil {
		log.WithError(err).Error("unable to complete request")
		return nil, err
	}
	unlock()

	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s returned HTTP %d", actionName, resp.StatusCode)
	}

	var response hnap.GetMultipleHNAPsResponse

	err = json.NewDecoder(resp.Body).Decode(&response)
	if err != nil {
		return nil, err
	}

	for k, v := range response.HNAP {
		// Raw JSON string
		logrus.WithField("name", k).Tracef("%s", v)
	}

	var (
		upstream       hnap.UpstreamChannelResponse
		downstream     hnap.DownstreamChannelResponse
		connection     hnap.HomeConnectionResponse
		startup        hnap.MotoStatusStartupSequenceResponse
		homeAddress    hnap.HomeAddressResponse
		software       hnap.MotoStatusSoftwareResponse
		connectionInfo hnap.MotoStatusConnectionInfoResponse
	)

	parses := map[string]interface{}{
		hnap.GetMotoStatusDownstreamChannelInfo: &downstream,
		hnap.GetMotoStatusUpstreamChannelInfo:   &upstream,
		hnap.GetHomeAddress:                     &homeAddress,
		hnap.GetMotoStatusSoftware:              &software,
		hnap.GetMotoStatusConnectionInfo:        &connectionInfo,
		hnap.GetHomeConnection:                  &connection,
		hnap.GetMotoStatusStartupSequence:       &startup,
	}

	for name, binding := range parses {
		data, err := response.GetJSON(name)
		if err != nil {
			return nil, fmt.Errorf("cannot fetch data: %w", err)
		}
		err = json.Unmarshal(data, binding)
		if err != nil {
			return nil, fmt.Errorf("cannot parse data: %w", err)
		}
	}

	uptime, err := connectionInfo.UptimeDuration()
	if err != nil {
		log.WithError(err).Debug("modem uptime not recorded")
	}

	return &Collection{
		Upstream:   upstream.Channels,
		Downstream: downstream.Channels,

		Online: connection.Online == hnap.Connected,

		SoftwareVersion: software.SoftwareVersion,
		SpecVersion:     software.SpecVersion,
		HardwareVersion: software.HardwareVersion,
		SerialNumber:    software.SerialNumber,

		CustomerVersion: software.CustomerVersion,
		BootFile:        startup.ConfigurationFileName,

		Uptime: uptime,
	}, nil
}

func (g *Gatherer) request(actionName, actionURI string, data io.Reader) (*http.Request, error) {
	return g.requestWithKey(actionName, actionURI, data, g.privateKey)
}

func (g *Gatherer) requestWithKey(actionName, actionURI string, data io.Reader, key []byte) (*http.Request, error) {
	req, err := http.NewRequest(http.MethodPost, g.endpoint.String(), data)
	if err != nil {
		return nil, err
	}

	hnapAuth, ts, err := digestAuth(actionURI, key)
	if err != nil {
		return nil, err
	}

	req.Header.Add(hSOAPAction, fmt.Sprintf(`"%s"`, actionURI))
	req.Header.Add(hHNAPAuth, fmt.Sprintf("%s %d", string(hnapAuth), ts))

	req.Header.Add("Content-Type", "application/json")
	req.Header.Add("Accept", "application/json")

	return req, nil
}

// Single use Unlock()er.
func unlockGuarded(lock sync.Locker) func() {
	var singleUse sync.Once
	return func() { singleUse.Do(lock.Unlock) }
}

// digestAuth prepares an authentication digest for calling a given SOAPAction.
func digestAuth(actionURI string, key []byte) ([]byte, int64, error) {
	ts := time.Now().Unix()
	data, err := digest(fmt.Sprintf(`%d"%s"`, ts, actionURI), key)
	return data, ts, err
}

// digest prepares an authentication digest for use with HNAP.
func digest(msg string, key []byte) ([]byte, error) {
	mac := hmac.New(md5.New, key)
	_, err := fmt.Fprint(mac, msg)
	if err != nil {
		return nil, err
	}
	digestData := mac.Sum(nil)

	digestHex := make([]byte, hex.EncodedLen(len(digestData)))
	hex.Encode(digestHex, digestData)
	return bytes.ToUpper(digestHex), nil
}
