// Package garage sets up a Garage cluster (https://garagehq.deuxfleurs.fr/)
// for Kiflet through its admin API (v2): the cluster layout, the access
// keys, the buckets, which key may do what in each, and their CORS and
// lifecycle rules. Each step is skipped when it is done already, so the
// setup runs at every deploy.
//
// The app itself talks to Garage only through the S3 API (pkg/storage);
// this package is for the one-off `kiflet setup-storage` job.
package garage

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Plan is what the cluster should hold.
type Plan struct {
	// Nodes is how many storage nodes the layout waits for before it is
	// made; a layout already made is left as it is (changing a running
	// cluster's layout is an operator's decision).
	Nodes int
	// Peers are the addresses of every node's machine, when there are
	// several: each is asked who it is, and told to the node set up here,
	// which tells the rest.
	Peers []string
	Keys  []Key
	// Buckets are made if missing; their grants, CORS and lifecycle rules
	// are set every time.
	Buckets []Bucket
}

// Key is an access key, imported with the ID and secret given so the
// app's settings can name them before the cluster exists.
type Key struct {
	ID, Secret, Name string
}

// Bucket is a bucket and its rules.
type Bucket struct {
	Name   string
	Grants []Grant
	// CORSOrigins may PUT and GET with a presigned URL from a browser.
	CORSOrigins []string
	// ExpireDays deletes objects that old; 0 keeps them.
	ExpireDays int
	// AbortUploadsDays removes multipart uploads left unfinished that long.
	AbortUploadsDays int
}

// Grant is what a key may do in a bucket.
type Grant struct {
	KeyID              string
	Read, Write, Owner bool
}

const (
	callTimeout   = 30 * time.Second
	healthTimeout = 10 * time.Second
	peerTimeout   = 5 * time.Second
	// maxAnswer is the most of an answer that is read.
	maxAnswer = 1 << 20
	// unknownDisk is what a node that doesn't say how big its disk is counts as.
	unknownDisk = 1 << 40
)

var (
	keyIDPattern  = regexp.MustCompile(`^GK[0-9a-f]{24}$`)
	secretPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
	// What Garage and S3 accept as a bucket name.
	bucketPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
)

// Validate says what is wrong with a plan before anything is changed.
func (p Plan) Validate() error {
	var errs []error
	if p.Nodes < 1 {
		errs = append(errs, errors.New("at least one node"))
	}
	keys := map[string]bool{}
	for _, k := range p.Keys {
		if !keyIDPattern.MatchString(k.ID) {
			errs = append(errs, fmt.Errorf("access key %q: "+
				"Garage's are GK and 24 hexadecimal characters (GK$(openssl rand -hex 12))", k.ID))
		}
		if !secretPattern.MatchString(k.Secret) {
			errs = append(errs, fmt.Errorf("the secret of %q: "+
				"Garage's are 64 hexadecimal characters (openssl rand -hex 32)", k.ID))
		}
		keys[k.ID] = true
	}
	for _, b := range p.Buckets {
		if !bucketPattern.MatchString(b.Name) {
			errs = append(errs, fmt.Errorf("bucket %q: lower-case letters, digits, dots and hyphens, 3 to 63", b.Name))
		}
		for _, g := range b.Grants {
			if !keys[g.KeyID] {
				errs = append(errs, fmt.Errorf("bucket %q grants a key the plan doesn't have, %q", b.Name, g.KeyID))
			}
		}
	}
	return errors.Join(errs...)
}

// Client calls a Garage node's admin API.
type Client struct {
	URL   string // e.g. http://garage:3903
	Token string
	HTTP  *http.Client
	// Log reports each step; nil logs nothing.
	Log func(format string, args ...any)

	peerTransport http.RoundTripper // the tests' other machines
}

var (
	// ErrNotFound is the admin API's 404.
	ErrNotFound = errors.New("not found")
	// ErrUnauthorized is its 401 and 403: the token is wrong, and waiting
	// won't change that.
	ErrUnauthorized = errors.New("the admin token was refused")
)

func (c *Client) logf(format string, args ...any) {
	if c.Log != nil {
		c.Log(format, args...)
	}
}

// call asks the admin API for something, and reads its answer into out unless that is nil.
func (c *Client) call(ctx context.Context, method, path string, query url.Values, body, out any) error {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
	}
	u := strings.TrimRight(c.URL, "/") + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: callTimeout}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return fmt.Errorf("%s %s: %w", method, path, ErrNotFound)
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return fmt.Errorf("%s %s: %w", method, path, ErrUnauthorized)
	case resp.StatusCode >= http.StatusMultipleChoices:
		return fmt.Errorf("%s %s: %s: %s", method, path, resp.Status, strings.TrimSpace(string(raw)))
	case err != nil:
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("%s %s: %w", method, path, err)
		}
	}
	return nil
}

// node is one of the cluster's, as the admin API describes it.
type node struct {
	ID            string  `json:"id"`
	Hostname      *string `json:"hostname"`
	Addr          *string `json:"addr"`
	IsUp          bool    `json:"isUp"`
	DataPartition *struct {
		Total int64 `json:"total"`
	} `json:"dataPartition"`
}

// clusterStatus is which nodes there are.
type clusterStatus struct {
	LayoutVersion int64  `json:"layoutVersion"`
	Nodes         []node `json:"nodes"`
}

// layout is which of them keep files.
type layout struct {
	Version int64 `json:"version"`
	Roles   []struct {
		ID string `json:"id"`
	} `json:"roles"`
}

// roleChange gives a node a place in the layout.
type roleChange struct {
	ID       string   `json:"id"`
	Zone     string   `json:"zone"`
	Capacity int64    `json:"capacity"`
	Tags     []string `json:"tags"`
}

// Healthy says whether the cluster can serve reads and writes: the admin
// API's /health, which needs no token.
func (c *Client) Healthy(ctx context.Context) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.URL, "/")+"/health", nil)
	if err != nil {
		return false
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: healthTimeout}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// Apply makes the cluster match the plan, waiting up to wait for the nodes
// to come up and the cluster to be healthy.
func (c *Client) Apply(ctx context.Context, p Plan, wait time.Duration) error {
	if err := p.Validate(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	if err := c.ensureLayout(ctx, p.Nodes, p.Peers); err != nil {
		return fmt.Errorf("layout: %w", err)
	}
	for !c.Healthy(ctx) {
		if err := sleep(ctx, time.Second); err != nil {
			return errors.New("the cluster isn't healthy: /health doesn't answer 200")
		}
	}
	for _, k := range p.Keys {
		if err := c.ensureKey(ctx, k); err != nil {
			return fmt.Errorf("key %s: %w", k.ID, err)
		}
	}
	for _, b := range p.Buckets {
		if err := c.ensureBucket(ctx, b); err != nil {
			return fmt.Errorf("bucket %s: %w", b.Name, err)
		}
	}
	return nil
}

// ensureLayout gives every node a role, each in a zone of its own, once
// the expected number are up. A layout with roles already is left alone.
func (c *Client) ensureLayout(ctx context.Context, want int, peers []string) error {
	for {
		// Nodes that have met find each other again by themselves, so one
		// that is away is no reason to stop.
		c.join(ctx, peers)
		if done, err := c.tryLayout(ctx, want); done || err != nil {
			return err
		}
		if err := sleep(ctx, 2*time.Second); err != nil {
			return err
		}
	}
}

// tryLayout makes the layout if it can be made, and says whether there is one now.
func (c *Client) tryLayout(ctx context.Context, want int) (bool, error) {
	var now layout
	if err := c.call(ctx, http.MethodGet, "/v2/GetClusterLayout", nil, nil, &now); err != nil {
		if ctx.Err() != nil || errors.Is(err, ErrUnauthorized) {
			return false, err
		}
		c.logf("waiting for Garage's admin API: %v", err)
		return false, nil
	}
	if len(now.Roles) > 0 {
		c.logf("layout version %d has %d node(s): left as it is", now.Version, len(now.Roles))
		return true, nil
	}
	var cluster clusterStatus
	if err := c.call(ctx, http.MethodGet, "/v2/GetClusterStatus", nil, nil, &cluster); err != nil {
		return false, err
	}
	var up []node
	for _, n := range cluster.Nodes {
		// A node that has just joined takes a moment to say how big
		// its disk is, which the layout records.
		if n.IsUp && (want == 1 || n.DataPartition != nil) {
			up = append(up, n)
		}
	}
	if len(up) < want {
		c.logf("%d of %d node(s) up; waiting", len(up), want)
		return false, nil
	}
	return true, c.makeLayout(ctx, now.Version, up)
}

// The ports of a node's admin API and of the nodes' own talk, the same on
// every machine (deployments/machines/store.yml).
const (
	adminPort = "3903"
	rpcPort   = "3901"
)

// join introduces the nodes at these addresses to the one set up here.
func (c *Client) join(ctx context.Context, addresses []string) {
	for _, a := range addresses {
		peer := *c
		peer.URL = "http://" + net.JoinHostPort(a, adminPort)
		peer.HTTP = &http.Client{Timeout: peerTimeout, Transport: c.peerTransport}
		var self struct {
			Success map[string]json.RawMessage `json:"success"`
		}
		err := peer.call(ctx, http.MethodGet, "/v2/GetNodeInfo", url.Values{"node": {"self"}}, nil, &self)
		if err != nil {
			c.logf("the node at %s doesn't answer yet: %v", a, err)
			continue
		}
		for id := range self.Success {
			if err := c.meet(ctx, id+"@"+net.JoinHostPort(a, rpcPort)); err != nil {
				c.logf("the node at %s: %v", a, err)
			}
		}
	}
}

// meet tells the node set up here of another.
func (c *Client) meet(ctx context.Context, other string) error {
	var results []struct {
		Success bool    `json:"success"`
		Error   *string `json:"error"`
	}
	if err := c.call(ctx, http.MethodPost, "/v2/ConnectClusterNodes", nil, []string{other}, &results); err != nil {
		return err
	}
	if len(results) == 1 && !results[0].Success && results[0].Error != nil {
		return errors.New(*results[0].Error)
	}
	return nil
}

// makeLayout gives these nodes their roles.
func (c *Client) makeLayout(ctx context.Context, version int64, nodes []node) error {
	roles := make([]roleChange, len(nodes))
	for i, n := range nodes {
		zone := fmt.Sprintf("zone%d", i+1)
		if n.Hostname != nil && *n.Hostname != "" {
			zone = *n.Hostname
		}
		// Of several, the machine's address, which outlives the container.
		if len(nodes) > 1 && n.Addr != nil {
			if host, _, err := net.SplitHostPort(*n.Addr); err == nil {
				zone = host
			}
		}
		// The disk's size: Garage spreads data in proportion to it.
		capacity := int64(unknownDisk)
		if n.DataPartition != nil && n.DataPartition.Total > 0 {
			capacity = n.DataPartition.Total
		}
		roles[i] = roleChange{ID: n.ID, Zone: zone, Capacity: capacity, Tags: []string{}}
	}
	change := map[string]any{"roles": roles}
	if err := c.call(ctx, http.MethodPost, "/v2/UpdateClusterLayout", nil, change, nil); err != nil {
		return err
	}
	version++
	change = map[string]any{"version": version}
	if err := c.call(ctx, http.MethodPost, "/v2/ApplyClusterLayout", nil, change, nil); err != nil {
		return err
	}
	c.logf("layout version %d: %d node(s)", version, len(roles))
	return nil
}

// ensureKey imports a key that the cluster doesn't have.
func (c *Client) ensureKey(ctx context.Context, k Key) error {
	err := c.call(ctx, http.MethodGet, "/v2/GetKeyInfo", url.Values{"id": {k.ID}}, nil, nil)
	if err == nil {
		return nil
	}
	if !errors.Is(err, ErrNotFound) {
		return err
	}
	name := cmp.Or(k.Name, k.ID)
	if err := c.call(ctx, http.MethodPost, "/v2/ImportKey", nil,
		map[string]any{"accessKeyId": k.ID, "secretAccessKey": k.Secret, "name": name}, nil); err != nil {
		return err
	}
	c.logf("key %s (%s) imported", k.ID, name)
	return nil
}

// ensureBucket makes a bucket if there is none, and sets its grants and rules.
func (c *Client) ensureBucket(ctx context.Context, b Bucket) error {
	var info struct {
		ID string `json:"id"`
	}
	err := c.call(ctx, http.MethodGet, "/v2/GetBucketInfo", url.Values{"globalAlias": {b.Name}}, nil, &info)
	if errors.Is(err, ErrNotFound) {
		err = c.call(ctx, http.MethodPost, "/v2/CreateBucket", nil, map[string]any{"globalAlias": b.Name}, &info)
		if err == nil {
			c.logf("bucket %s made", b.Name)
		}
	}
	if err != nil {
		return err
	}
	for _, g := range b.Grants {
		if err := c.call(ctx, http.MethodPost, "/v2/AllowBucketKey", nil, map[string]any{
			"bucketId": info.ID, "accessKeyId": g.KeyID,
			"permissions": map[string]bool{"read": g.Read, "write": g.Write, "owner": g.Owner},
		}, nil); err != nil {
			return err
		}
	}
	// The rules are replaced whole, so a rule taken out of the plan goes.
	return c.call(ctx, http.MethodPost, "/v2/UpdateBucket", url.Values{"id": {info.ID}},
		map[string]any{"corsRules": b.cors(), "lifecycleRules": b.lifecycle()}, nil)
}

// cors is which pages may use the bucket's presigned URLs, as Garage takes it.
func (b Bucket) cors() []map[string]any {
	if len(b.CORSOrigins) == 0 {
		return []map[string]any{}
	}
	return []map[string]any{{
		"AllowedOrigin": b.CORSOrigins,
		"AllowedMethod": []string{"GET", "HEAD", "PUT"},
		"AllowedHeader": []string{"*"},
		"ExposeHeader":  []string{"ETag"},
		"MaxAgeSeconds": 3600,
	}}
}

// lifecycle is what the bucket deletes by itself, as Garage takes it.
func (b Bucket) lifecycle() []map[string]any {
	rules := []map[string]any{}
	if b.ExpireDays > 0 {
		rules = append(rules, map[string]any{
			"ID": "expire", "Status": "Enabled", "Filter": map[string]any{"Prefix": ""},
			"Expiration": map[string]any{"Days": b.ExpireDays},
		})
	}
	if b.AbortUploadsDays > 0 {
		rules = append(rules, map[string]any{
			"ID": "abort-uploads", "Status": "Enabled", "Filter": map[string]any{"Prefix": ""},
			"AbortIncompleteMultipartUpload": map[string]any{"DaysAfterInitiation": b.AbortUploadsDays},
		})
	}
	return rules
}

// sleep waits for d, unless ctx ends first.
func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
