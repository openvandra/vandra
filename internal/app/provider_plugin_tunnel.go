package app

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	providerPluginCatalogQuery = "provider.pluginCatalog"
	providerPluginChangedQuery = "provider.pluginChanged"
	providerDirectoryQuery     = "provider.directory"
	providerProxyChannel       = "provider.proxy"

	providerDirectorySyncEvery = 2 * time.Minute
	providerProxyChunkSize     = 16 << 10
	providerProxyOpenTimeout   = 15 * time.Second
)

// providerPluginCatalogSharer answers peer Nodes asking for this Node's
// sanitized provider plugin directory. Private LOCAL_ONLY entries and all
// secrets are withheld.
type providerPluginCatalogSharer struct{ a *App }

func (q providerPluginCatalogSharer) Query(_ context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	if proto.Unmarshal(args, &apppb.ListProviderPluginCatalog{}) != nil {
		return nil, invalid("malformed query")
	}
	return proto.Marshal(q.a.sharedProviderPluginCatalog())
}

// providerPluginCatalogTold wakes the directory sync loop when a peer Node's
// provider plugin catalog changes.
type providerPluginCatalogTold struct{ a *App }

func (q providerPluginCatalogTold) Query(_ context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	if proto.Unmarshal(args, &apppb.ProviderPluginChanged{}) != nil {
		return nil, invalid("malformed query")
	}
	signal(q.a.providerDirectoryPull)
	return nil, nil
}

// providerDirectoryLister answers devices and peer Nodes with the merged
// Network-wide sanitized provider directory across local and remote egress Nodes.
type providerDirectoryLister struct{ a *App }

func (q providerDirectoryLister) Query(_ context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if proto.Unmarshal(args, &apppb.ListProviderDirectory{}) != nil {
		return nil, invalid("malformed query")
	}
	includeLocal := peer.Role != keywire.RoleOwner
	return proto.Marshal(q.a.mergedProviderDirectory(includeLocal))
}

func (a *App) sharedProviderPluginCatalog() *apppb.ProviderPluginCatalog {
	selfNode := a.selfID()
	a.providerPlugin.mu.RLock()
	defer a.providerPlugin.mu.RUnlock()

	out := &apppb.ProviderPluginCatalog{
		NodeId:    selfNode,
		PluginId:  a.providerPlugin.pluginID,
		UpdatedMs: time.Now().UnixMilli(),
	}
	if !a.providerPlugin.active {
		return out
	}
	for _, entry := range a.providerPlugin.localCatalog {
		if entry.GetExposure() == apppb.ProviderExposure_PROVIDER_EXPOSURE_LOCAL_ONLY {
			continue
		}
		cp := proto.CloneOf(entry)
		cp.EgressNode = selfNode
		cp.PluginId = a.providerPlugin.pluginID
		out.Providers = append(out.Providers, cp)
	}
	slices.SortFunc(out.Providers, func(x, y *apppb.RemoteProviderEntry) int {
		return cmp.Compare(x.GetId(), y.GetId())
	})
	return out
}

func (a *App) mergedProviderDirectory(includeLocal bool) *apppb.ProviderDirectory {
	selfNode := a.selfID()
	a.providerPlugin.mu.RLock()
	defer a.providerPlugin.mu.RUnlock()

	out := &apppb.ProviderDirectory{}
	seen := map[string]bool{}

	if a.providerPlugin.active {
		for _, entry := range a.providerPlugin.localCatalog {
			if !includeLocal && entry.GetExposure() == apppb.ProviderExposure_PROVIDER_EXPOSURE_LOCAL_ONLY {
				continue
			}
			cp := proto.CloneOf(entry)
			cp.EgressNode = selfNode
			cp.PluginId = a.providerPlugin.pluginID
			cp.AvailableHere = cp.GetOnline()
			if !cp.AvailableHere {
				cp.UnavailableReason = "offline"
			}
			out.Providers = append(out.Providers, cp)
			seen[selfNode+"/"+cp.GetId()] = true
		}
	}

	for nodeID, cat := range a.providerPlugin.remoteCatalogs {
		for _, entry := range cat.entries {
			key := nodeID + "/" + entry.GetId()
			if seen[key] {
				continue
			}
			cp := proto.CloneOf(entry)
			cp.EgressNode = nodeID
			cp.Online = cat.online && entry.GetOnline()
			avail, reason := remoteEntryAvailability(cp, selfNode)
			cp.AvailableHere = avail
			cp.UnavailableReason = reason
			out.Providers = append(out.Providers, cp)
			seen[key] = true
		}
	}

	slices.SortFunc(out.Providers, func(x, y *apppb.RemoteProviderEntry) int {
		if c := cmp.Compare(x.GetEgressNode(), y.GetEgressNode()); c != 0 {
			return c
		}
		return cmp.Compare(x.GetId(), y.GetId())
	})
	return out
}

func remoteEntryAvailability(entry *apppb.RemoteProviderEntry, selfNode string) (bool, string) {
	if !entry.GetOnline() {
		return false, "egress offline"
	}
	switch entry.GetExposure() {
	case apppb.ProviderExposure_PROVIDER_EXPOSURE_NETWORK_VIA_EXIT:
		return true, ""
	case apppb.ProviderExposure_PROVIDER_EXPOSURE_RESTRICTED:
		if slices.Contains(entry.GetAllowedNodes(), selfNode) {
			return true, ""
		}
		return false, "restricted"
	case apppb.ProviderExposure_PROVIDER_EXPOSURE_AGENT_PINNED_EXIT:
		if len(entry.GetAllowedNodes()) > 0 && !slices.Contains(entry.GetAllowedNodes(), selfNode) {
			return false, "restricted"
		}
		if agent := strings.TrimSpace(entry.GetPinnedAgent()); agent != "" {
			return true, "via agent bridge (" + agent + ")"
		}
		return true, "via agent bridge"
	default:
		return false, "local only"
	}
}

func (a *App) providerDirectorySyncLoop(ctx context.Context) {
	if a.Nodes == nil {
		return
	}
	tick := time.NewTicker(providerDirectorySyncEvery)
	defer tick.Stop()
	a.pullAllProviderPluginCatalogs(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			a.pullAllProviderPluginCatalogs(ctx)
		case <-a.providerDirectoryPull:
			a.pullAllProviderPluginCatalogs(ctx)
		}
	}
}

func (a *App) pullAllProviderPluginCatalogs(ctx context.Context) {
	if a.Nodes == nil {
		return
	}
	peers := a.Nodes.Others()
	known := make(map[string]bool, len(peers))
	for _, n := range peers {
		known[n.ID.String()] = true
		pCtx, cancel := context.WithTimeout(ctx, syncTimeout)
		cl, err := a.Nodes.Client(pCtx, n.ID)
		if err != nil {
			cancel()
			a.markRemoteCatalogOffline(n.ID.String())
			continue
		}
		raw, err := cl.Query(pCtx, providerPluginCatalogQuery, nil)
		cancel()
		if err != nil {
			a.markRemoteCatalogOffline(n.ID.String())
			continue
		}
		var cat apppb.ProviderPluginCatalog
		if proto.Unmarshal(raw, &cat) != nil {
			continue
		}
		a.storeRemoteCatalog(n.ID.String(), &cat)
	}
	a.providerPlugin.mu.Lock()
	for nodeID := range a.providerPlugin.remoteCatalogs {
		if !known[nodeID] {
			delete(a.providerPlugin.remoteCatalogs, nodeID)
		}
	}
	a.providerPlugin.mu.Unlock()
}

func (a *App) storeRemoteCatalog(nodeID string, cat *apppb.ProviderPluginCatalog) {
	entries := make(map[string]*apppb.RemoteProviderEntry, len(cat.GetProviders()))
	for _, e := range cat.GetProviders() {
		id := strings.TrimSpace(e.GetId())
		if id == "" || e.GetExposure() == apppb.ProviderExposure_PROVIDER_EXPOSURE_LOCAL_ONLY {
			continue
		}
		cp := proto.CloneOf(e)
		cp.EgressNode = nodeID
		entries[id] = cp
	}
	a.providerPlugin.mu.Lock()
	if a.providerPlugin.remoteCatalogs == nil {
		a.providerPlugin.remoteCatalogs = map[string]*remoteNodeCatalog{}
	}
	a.providerPlugin.remoteCatalogs[nodeID] = &remoteNodeCatalog{
		nodeID:    nodeID,
		pluginID:  cat.GetPluginId(),
		updatedMs: cat.GetUpdatedMs(),
		online:    true,
		entries:   entries,
	}
	a.providerPlugin.mu.Unlock()
}

func (a *App) markRemoteCatalogOffline(nodeID string) {
	a.providerPlugin.mu.Lock()
	if cat, ok := a.providerPlugin.remoteCatalogs[nodeID]; ok {
		cat.online = false
	}
	a.providerPlugin.mu.Unlock()
}

func (a *App) notifyPeersProviderPluginChanged(ctx context.Context) {
	if a.Nodes == nil {
		return
	}
	a.eachOtherNode(ctx, func(ctx context.Context, cl *state.Client) {
		_, _ = cl.Query(ctx, providerPluginChangedQuery, nil)
	})
}

// remoteProxyTarget returns an online, HTTP-proxyable remote pinned-egress
// entry on egressNodeID accessible by this Node. AGENT_PINNED_EXIT entries are
// never directly HTTP-proxied (they require Vandra's native Engine Bridge via
// bridge.turn).
func (a *App) remoteProxyTarget(egressNodeID, providerID string) (*apppb.RemoteProviderEntry, bool) {
	selfNode := a.selfID()
	a.providerPlugin.mu.RLock()
	defer a.providerPlugin.mu.RUnlock()
	cat, ok := a.providerPlugin.remoteCatalogs[egressNodeID]
	if !ok || !cat.online {
		return nil, false
	}
	entry, ok := cat.entries[providerID]
	if !ok || !entry.GetOnline() {
		return nil, false
	}
	switch entry.GetExposure() {
	case apppb.ProviderExposure_PROVIDER_EXPOSURE_NETWORK_VIA_EXIT:
		cp := proto.CloneOf(entry)
		cp.EgressNode = egressNodeID
		return cp, true
	case apppb.ProviderExposure_PROVIDER_EXPOSURE_RESTRICTED:
		if slices.Contains(entry.GetAllowedNodes(), selfNode) {
			cp := proto.CloneOf(entry)
			cp.EgressNode = egressNodeID
			return cp, true
		}
	}
	return nil, false
}

// RemotePinnedReached returns a local loopback Provider handle for a remote
// pinned-egress provider hosted on egressNodeID (even when this Node has no
// provider plugin installed). Traffic is tunneled end-to-end encrypted over
// Keywire ("provider.proxy") to egressNodeID; credentials never leave the
// egress Node.
func (a *App) RemotePinnedReached(egressNodeID, providerID, dialect string) (*Provider, error) {
	entry, ok := a.remoteProxyTarget(egressNodeID, providerID)
	if !ok {
		return nil, providerPluginUnavailable()
	}
	if len(entry.GetDialects()) > 0 && !slices.Contains(entry.GetDialects(), dialect) {
		return nil, invalid("dialect not served by remote provider")
	}
	a.providerPlugin.mu.RLock()
	proxyURL := a.providerPlugin.proxyURL
	a.providerPlugin.mu.RUnlock()
	if proxyURL == "" {
		return nil, providerPluginUnavailable()
	}
	_, tokenFile, err := a.ensureProviderProxyToken(egressNodeID, providerID)
	if err != nil {
		return nil, providerPluginUnavailable()
	}
	base := proxyURL + providerProxyPathPrefix + "node/" + url.PathEscape(egressNodeID) + "/" + url.PathEscape(providerID)
	if dialect == lResponses || dialect == lChat {
		base += "/v1"
	}
	return &Provider{
		ID:         entry.GetId(),
		Name:       entry.GetName(),
		Kind:       apppb.ProviderKind_PROVIDER_KIND_ENDPOINT,
		Dialect:    dialect,
		BaseURL:    base,
		SecretFile: tokenFile,
		Models:     slices.Clone(entry.GetModels()),
	}, nil
}

// serveProviderProxy handles the Keywire E2E channel "provider.proxy" on an
// egress Node, enforcing exposure policy and forwarding the HTTP request
// strictly over the local peer-UID-verified 0600 UDS to the provider/1 plugin.
func (a *App) serveProviderProxy(ctx context.Context, peer keywire.Peer, head []byte, ch state.Channel) error {
	if peer.Role != keywire.RoleOwner || !a.networkNode(peer) {
		return forbidden()
	}
	var open apppb.ProviderProxyOpen
	if err := proto.Unmarshal(head, &open); err != nil {
		return invalid("malformed provider proxy open")
	}
	providerID := strings.TrimSpace(open.GetProviderId())
	if providerID == "" || strings.Contains(providerID, "/") || strings.Contains(providerID, "..") {
		return invalid("invalid provider id")
	}
	if !allowedProxyMethod(open.GetMethod()) || !allowedProxyPath(open.GetPath()) {
		return invalid("disallowed proxy method or path")
	}

	a.providerPlugin.mu.RLock()
	active := a.providerPlugin.active && a.providerPlugin.capabilities["proxy"]
	client := a.providerPlugin.client
	helperToken := a.providerPlugin.helperToken
	entry := a.providerPlugin.localCatalog[providerID]
	a.providerPlugin.mu.RUnlock()

	if !active || client == nil || entry == nil || !entry.GetOnline() {
		return providerPluginUnavailable()
	}
	switch entry.GetExposure() {
	case apppb.ProviderExposure_PROVIDER_EXPOSURE_NETWORK_VIA_EXIT:
		// Allowed for any authenticated Network Node.
	case apppb.ProviderExposure_PROVIDER_EXPOSURE_RESTRICTED:
		if !slices.Contains(entry.GetAllowedNodes(), peer.Node.String()) {
			return forbidden()
		}
	case apppb.ProviderExposure_PROVIDER_EXPOSURE_AGENT_PINNED_EXIT:
		return &state.Rejection{Code: "forbidden", Message: "provider requires agent-pinned exit via bridge.turn"}
	default:
		return forbidden()
	}

	reqCtx, cancelReq := context.WithTimeout(ctx, 10*time.Minute)
	defer cancelReq()
	recvCtx, cancelRecv := context.WithCancel(reqCtx)
	defer cancelRecv()

	// Stream request body frames from Keywire channel into the UDS HTTP request.
	pr, pw := io.Pipe()
	reqDone := make(chan struct{})
	go func() {
		defer close(reqDone)
		var total int64
		for {
			raw, err := ch.Recv(recvCtx)
			if errors.Is(err, io.EOF) {
				_ = pw.Close()
				return
			}
			if err != nil {
				_ = pw.CloseWithError(err)
				return
			}
			var frame apppb.ProviderProxyFrame
			if err := proto.Unmarshal(raw, &frame); err != nil {
				_ = pw.CloseWithError(err)
				return
			}
			if frame.GetDone() {
				_ = pw.Close()
				return
			}
			if chunk := frame.GetChunk(); len(chunk) > 0 {
				total += int64(len(chunk))
				if total > maxProviderProxyBody {
					_ = pw.CloseWithError(errors.New("request body too large"))
					return
				}
				if _, err := pw.Write(chunk); err != nil {
					return
				}
			}
		}
	}()

	targetURL := "http://vandra/v1/proxy/" + url.PathEscape(providerID) + open.GetPath()
	if q := strings.TrimPrefix(open.GetQuery(), "?"); q != "" {
		targetURL += "?" + q
	}
	req, err := http.NewRequestWithContext(reqCtx, open.GetMethod(), targetURL, pr)
	if err != nil {
		cancelRecv()
		_ = pr.Close()
		<-reqDone
		return err
	}
	for k, v := range open.GetHeaders() {
		if allowedProxyRequestHeader(k) {
			req.Header.Set(k, v)
		}
	}
	if helperToken != "" {
		req.Header.Set("Authorization", "Bearer "+helperToken)
	}

	res, err := client.Do(req)
	if err != nil {
		cancelRecv()
		_ = pr.Close()
		<-reqDone
		return providerPluginUnavailable()
	}
	defer func() {
		cancelRecv()
		_ = res.Body.Close()
		_ = pr.Close()
		<-reqDone
	}()

	respHeaders := map[string]string{}
	for k, vals := range res.Header {
		if allowedProxyResponseHeader(k) && len(vals) > 0 {
			respHeaders[k] = vals[0]
		}
	}
	headFrame, err := proto.Marshal(&apppb.ProviderProxyFrame{
		Kind: &apppb.ProviderProxyFrame_Head{
			Head: &apppb.ProviderProxyResponseHead{
				Status:  int32(res.StatusCode),
				Headers: respHeaders,
			},
		},
	})
	if err != nil {
		return err
	}
	if err := ch.Send(ctx, headFrame); err != nil {
		return err
	}

	buf := make([]byte, providerProxyChunkSize)
	for {
		n, rerr := res.Body.Read(buf)
		if n > 0 {
			chunkFrame, err := proto.Marshal(&apppb.ProviderProxyFrame{
				Kind: &apppb.ProviderProxyFrame_Chunk{Chunk: slices.Clone(buf[:n])},
			})
			if err != nil {
				return err
			}
			if err := ch.Send(ctx, chunkFrame); err != nil {
				return err
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			errFrame, _ := proto.Marshal(&apppb.ProviderProxyFrame{
				Kind: &apppb.ProviderProxyFrame_Error{Error: "upstream stream failed"},
			})
			_ = ch.Send(ctx, errFrame)
			return nil
		}
	}
	doneFrame, err := proto.Marshal(&apppb.ProviderProxyFrame{
		Kind: &apppb.ProviderProxyFrame_Done{Done: true},
	})
	if err != nil {
		return err
	}
	return ch.Send(ctx, doneFrame)
}

func (a *App) tunnelProviderProxyHTTP(w http.ResponseWriter, r *http.Request, entry *apppb.RemoteProviderEntry, targetPath string) {
	if a.Nodes == nil {
		http.Error(w, "remote egress unavailable", http.StatusServiceUnavailable)
		return
	}
	egressNode, ok := parseNodeID(entry.GetEgressNode())
	if !ok {
		http.Error(w, "invalid egress node", http.StatusBadGateway)
		return
	}
	if !allowedProxyMethod(r.Method) || !allowedProxyPath(targetPath) {
		http.Error(w, "method or path not allowed", http.StatusBadRequest)
		return
	}

	openCtx, cancelOpen := context.WithTimeout(r.Context(), providerProxyOpenTimeout)
	cl, err := a.Nodes.Client(openCtx, egressNode)
	cancelOpen()
	if err != nil {
		a.markRemoteCatalogOffline(entry.GetEgressNode())
		http.Error(w, "egress node unreachable", http.StatusBadGateway)
		return
	}

	reqHeaders := map[string]string{}
	for k, vals := range r.Header {
		if allowedProxyRequestHeader(k) && len(vals) > 0 {
			reqHeaders[k] = vals[0]
		}
	}
	openPayload, err := proto.Marshal(&apppb.ProviderProxyOpen{
		ProviderId: entry.GetId(),
		Method:     r.Method,
		Path:       targetPath,
		Query:      r.URL.RawQuery,
		Headers:    reqHeaders,
	})
	if err != nil {
		http.Error(w, "marshal proxy open failed", http.StatusInternalServerError)
		return
	}

	ch, err := cl.OpenChannel(r.Context(), providerProxyChannel, openPayload)
	if err != nil {
		var fail *state.Failure
		if errors.As(err, &fail) && fail.Code == "forbidden" {
			http.Error(w, "provider access forbidden", http.StatusForbidden)
			return
		}
		http.Error(w, "egress proxy unavailable", http.StatusBadGateway)
		return
	}
	defer func() { _ = ch.Close() }()

	sendCtx, cancelSend := context.WithCancel(r.Context())
	defer cancelSend()
	sendErr := make(chan error, 1)
	go func() {
		defer close(sendErr)
		if r.Body != nil {
			buf := make([]byte, providerProxyChunkSize)
			var total int64
			for {
				n, rerr := r.Body.Read(buf)
				if n > 0 {
					total += int64(n)
					if total > maxProviderProxyBody {
						_ = ch.Close()
						sendErr <- errors.New("request body too large")
						return
					}
					frame, err := proto.Marshal(&apppb.ProviderProxyFrame{
						Kind: &apppb.ProviderProxyFrame_Chunk{Chunk: slices.Clone(buf[:n])},
					})
					if err != nil {
						_ = ch.Close()
						sendErr <- err
						return
					}
					if err := ch.Send(sendCtx, frame); err != nil {
						sendErr <- err
						return
					}
				}
				if errors.Is(rerr, io.EOF) {
					break
				}
				if rerr != nil {
					_ = ch.Close()
					sendErr <- rerr
					return
				}
			}
		}
		doneFrame, err := proto.Marshal(&apppb.ProviderProxyFrame{
			Kind: &apppb.ProviderProxyFrame_Done{Done: true},
		})
		if err != nil {
			_ = ch.Close()
			sendErr <- err
			return
		}
		if err := ch.Send(sendCtx, doneFrame); err != nil {
			sendErr <- err
		}
	}()

	flusher, _ := w.(http.Flusher)
	wroteHead := false
	for {
		raw, err := ch.Recv(r.Context())
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if !wroteHead {
				var fail *state.Failure
				if errors.As(err, &fail) && fail.Code == "forbidden" {
					http.Error(w, "provider access forbidden", http.StatusForbidden)
					return
				}
				http.Error(w, "egress stream failed", http.StatusBadGateway)
			}
			return
		}
		var frame apppb.ProviderProxyFrame
		if err := proto.Unmarshal(raw, &frame); err != nil {
			if !wroteHead {
				http.Error(w, "malformed egress response", http.StatusBadGateway)
			}
			return
		}
		switch k := frame.Kind.(type) {
		case *apppb.ProviderProxyFrame_Head:
			if wroteHead {
				continue
			}
			for hk, hv := range k.Head.GetHeaders() {
				if allowedProxyResponseHeader(hk) {
					w.Header().Set(hk, hv)
				}
			}
			status := int(k.Head.GetStatus())
			if status < 100 || status > 599 {
				status = http.StatusBadGateway
			}
			w.WriteHeader(status)
			wroteHead = true
			if flusher != nil {
				flusher.Flush()
			}
		case *apppb.ProviderProxyFrame_Chunk:
			if !wroteHead {
				w.WriteHeader(http.StatusOK)
				wroteHead = true
			}
			_, _ = w.Write(k.Chunk)
			if flusher != nil {
				flusher.Flush()
			}
		case *apppb.ProviderProxyFrame_Error:
			if !wroteHead {
				http.Error(w, "egress proxy error", http.StatusBadGateway)
			}
			return
		case *apppb.ProviderProxyFrame_Done:
			return
		}
	}
}

func allowedProxyMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodPost
}

func allowedProxyPath(p string) bool {
	switch p {
	case "/v1/messages", "/v1/messages/count_tokens", "/v1/responses", "/v1/chat/completions", "/v1/models", "/models":
		return true
	default:
		return false
	}
}

func allowedProxyRequestHeader(k string) bool {
	switch strings.ToLower(k) {
	case "content-type", "accept", "anthropic-version", "anthropic-beta", "openai-beta":
		return true
	default:
		return false
	}
}

func allowedProxyResponseHeader(k string) bool {
	switch strings.ToLower(k) {
	case "content-type", "cache-control", "x-request-id", "request-id", "retry-after":
		return true
	default:
		return false
	}
}
