package ratelimit

import (
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

// ProxiesPrivate and ProxiesNone are ParseProxies' words for PrivateNetworks and for no proxy at all
const (
	ProxiesPrivate = "private"
	ProxiesNone    = "none"
)

// PrivateNetworks are the addresses the internet can't send from: this machine, private networks and carriers' shared
// range, which some hosts put their proxies in. A proxy beside the app connects from one.
var PrivateNetworks = []netip.Prefix{
	netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("fc00::/7"), netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("100.64.0.0/10"),
}

/*
ParseProxies reads a setting naming the proxies in front of the app, for Clients.Proxies: addresses and CIDR ranges
separated by commas, among them "private" for PrivateNetworks, or "none" alone for no proxy. "" is "private".
*/
func ParseProxies(setting string) ([]netip.Prefix, error) {
	setting = strings.TrimSpace(setting)
	switch setting {
	case "":
		return slices.Clone(PrivateNetworks), nil
	case ProxiesNone:
		return nil, nil
	}
	var proxies []netip.Prefix
	for part := range strings.SplitSeq(setting, ",") {
		part = strings.TrimSpace(part)
		if part == ProxiesPrivate {
			proxies = append(proxies, PrivateNetworks...)
			continue
		}
		prefix, err := netip.ParsePrefix(part)
		if err != nil {
			addr, addrErr := netip.ParseAddr(part)
			if addrErr != nil || addr.Zone() != "" {
				return nil, fmt.Errorf("%q isn't an IP address, a CIDR range or %q (%q goes alone)", part, ProxiesPrivate, ProxiesNone)
			}
			prefix = netip.PrefixFrom(addr, addr.BitLen())
		}
		if prefix.Addr().Is4In6() {
			return nil, fmt.Errorf("write %q as an IPv4 address or range", part)
		}
		proxies = append(proxies, prefix.Masked())
	}
	return proxies, nil
}

/*
Clients says which client a request came from. The zero value trusts no proxy: the client is whoever connected.

Behind a proxy that would be the proxy, for everyone. So a connection from one of Proxies counts as the client the proxy
names in X-Forwarded-For. Each proxy adds who connected to it at the end, and anything before that is only what the client
sent, so it's read from the end: past Proxies, up to the first address that isn't one. A client can't fake that as long as
Proxies holds only proxies, and each of them adds to the header or replaces it. PrivateNetworks holds more than proxies
when clients are on a private network too: name the proxies exactly there.
*/
type Clients struct {
	Proxies []netip.Prefix
}

// Addr is the address r came from, the zero Addr when it has none, as on a Unix socket
func (c Clients) Addr(r *http.Request) netip.Addr {
	addr, ok := parseAddr(r.RemoteAddr)
	if !ok || !c.proxy(addr) {
		return addr
	}
	// a proxy may add a header line of its own rather than add to the last one: together they're one list
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for _, hop := range slices.Backward(hops) {
		next, ok := parseAddr(strings.TrimSpace(hop))
		if !ok {
			break
		}
		addr = next
		if !c.proxy(addr) {
			break
		}
	}
	return addr
}

// Key is r's client as a Check key: its IPv4 address, or its IPv6 /64, the least one network is given, so moving around
// in it doesn't start over. Many are given more: hold Network to a rate too.
func (c Clients) Key(r *http.Request) string { return c.key(r, 64) }

// Network is the widest network r's client may hold all of, as a Check key: its IPv4 address (so the same as Key), or its
// IPv6 /48. Some providers split a /48 among customers, so a rate for everyone in it should be higher than Key's.
func (c Clients) Network(r *http.Request) string { return c.key(r, 48) }

func (c Clients) key(r *http.Request, bits int) string {
	addr := c.Addr(r)
	if addr.Is6() {
		prefix, _ := addr.Prefix(bits)
		return prefix.String()
	}
	return addr.String()
}

func (c Clients) proxy(addr netip.Addr) bool {
	return slices.ContainsFunc(c.Proxies, func(p netip.Prefix) bool { return p.Contains(addr) })
}

// parseAddr reads an address with or without a port, an IPv4 one in IPv6 form as IPv4
func parseAddr(s string) (netip.Addr, bool) {
	if withPort, err := netip.ParseAddrPort(s); err == nil {
		return withPort.Addr().Unmap().WithZone(""), true
	}
	addr, err := netip.ParseAddr(strings.Trim(s, "[]"))
	return addr.Unmap().WithZone(""), err == nil
}
