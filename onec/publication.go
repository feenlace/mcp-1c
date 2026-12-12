package onec

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var ErrPublicationURL = errors.New("Укажите полный HTTP(S)-адрес публикации 1С без учётных данных, строки запроса и фрагмента")
var ErrPublicationRedirect = errors.New("Переход выходит за пределы адреса этой публикации. Укажите конечный адрес HTTP-сервиса 1С")
var errPublicationRequest = errors.New("Запрос выходит за пределы настроенной публикации 1С")
var errPublicationRedirectLimit = errors.New("Слишком много перенаправлений 1С. Укажите конечный адрес HTTP-сервиса")

// PublicationURL validates a settings address before it can be saved, shown or dialed.
func PublicationURL(raw string) (*url.URL, error) {
	u, err := publicationURL(raw, false)
	if err != nil {
		return nil, ErrPublicationURL
	}
	return u, nil
}

// ExplicitPublicationURL retains the credentials in a supported explicit CLI address.
func ExplicitPublicationURL(raw string) (*url.URL, error) {
	return publicationURL(raw, true)
}

func publicationURL(raw string, allowUserinfo bool) (*url.URL, error) {
	separated, err := SplitURLCredentials(raw)
	if err != nil {
		return nil, err
	}
	if separated.HadUserinfo && !allowUserinfo {
		return nil, ErrPublicationURL
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.ForceQuery || u.RawQuery != "" || strings.Contains(raw, "#") {
		return nil, ErrPublicationURL
	}
	host := publicationHostname(u)
	if !utf8.ValidString(u.Hostname()) {
		return nil, ErrPublicationURL
	}
	if port := u.Port(); port != "" {
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil || number == 0 {
			return nil, ErrPublicationURL
		}
		u.Host = net.JoinHostPort(host, strconv.FormatUint(number, 10))
	} else if strings.ContainsRune(host, ':') {
		u.Host = "[" + host + "]"
	} else {
		u.Host = host
	}
	p, ok := publicationPath(u)
	if !ok {
		return nil, ErrPublicationURL
	}
	u.RawPath = strings.TrimSuffix(encodedPath(u), "/")
	u.Path = p
	return u, nil
}

func encodedPath(u *url.URL) string {
	raw := rawPathOf(u)
	if raw == u.EscapedPath() {
		return raw
	}
	// Escape raw characters without re-encoding existing percent escapes.
	return strings.ReplaceAll((&url.URL{Path: raw}).EscapedPath(), "%25", "%")
}

func unambiguousPath(u *url.URL) bool {
	raw := rawPathOf(u)
	escaped := strings.ToLower(raw)
	// Encoded separators or nested escapes can have different meanings in a proxy and 1C.
	if strings.Contains(escaped, "%2f") || strings.Contains(escaped, "%5c") ||
		!utf8.ValidString(u.Path) || strings.ContainsRune(u.Path, '\\') ||
		strings.ContainsFunc(u.Path, unicode.IsControl) {
		return false
	}
	if strings.Contains(escaped, "%2e") {
		for segment := range strings.SplitSeq(raw, "/") {
			decoded, _ := url.PathUnescape(segment)
			if (decoded == "." || decoded == "..") && segment != decoded {
				return false
			}
		}
	}
	for i := 0; i+2 < len(u.Path); i++ {
		if u.Path[i] == '%' && strings.ContainsRune("0123456789abcdefABCDEF", rune(u.Path[i+1])) &&
			strings.ContainsRune("0123456789abcdefABCDEF", rune(u.Path[i+2])) {
			return false
		}
	}
	return true
}

func publicationPath(u *url.URL) (string, bool) {
	p := strings.TrimSuffix(u.Path, "/")
	return p, unambiguousPath(u) && (p == "" || (p != "/" && path.Clean(p) == p))
}

func publicationHostname(u *url.URL) string {
	host := u.Hostname()
	if address, err := netip.ParseAddr(host); err == nil {
		return address.String()
	}
	// DNS ignores ASCII case. Unicode folding can merge different DNS names.
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, host)
}

func samePublicationOrigin(a, b *url.URL) bool {
	return a != nil && b != nil && a.Scheme == b.Scheme && utf8.ValidString(b.Hostname()) &&
		publicationHostname(a) == publicationHostname(b) &&
		portOrDefault(a.Scheme, a.Port()) == portOrDefault(b.Scheme, b.Port())
}

func SamePublication(a, b *url.URL) bool {
	return samePublicationOrigin(a, b) && a.Path == b.Path
}

func (c *Client) publicationTarget(u *url.URL) (string, bool) {
	target, valid := publicationPath(u)
	root := c.publicationRoot
	return target, valid && u.User == nil && samePublicationOrigin(root, u) &&
		(root.Path == "" || target == root.Path || strings.HasPrefix(target, root.Path+"/"))
}

// WithPublicationScope confines requests and upstream error details for an opted-in client.
func WithPublicationScope() Option {
	return func(c *Client) {
		root, err := PublicationURL(c.BaseURL)
		if err != nil {
			c.baseErr = ErrPublicationURL
			return
		}
		c.BaseURL = root.String()
		c.publicationRoot = root
		c.HTTPClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if checkRedirectSameOrigin(req, via) != nil {
				if !samePublicationOrigin(root, req.URL) {
					return ErrPublicationRedirect
				}
				return errPublicationRedirectLimit
			}
			// net/http resolves Location before this callback. Check the original escapes as well.
			reference, err := url.Parse(req.Response.Header.Get("Location"))
			if err != nil || !unambiguousPath(reference) {
				return ErrPublicationRedirect
			}
			reference.RawPath = encodedPath(reference)
			req.URL = via[len(via)-1].URL.ResolveReference(reference)
			target, allowed := c.publicationTarget(req.URL)
			if allowed && root.Path == "" {
				requested, valid := publicationPath(via[0].URL)
				allowed = valid && target == requested
			}
			if !allowed {
				return ErrPublicationRedirect
			}
			return nil
		}
	}
}

// SafePublicationText omits response fields that contain a selected profile's password.
func (c *Client) SafePublicationText(value string) string {
	if c.publicationRoot != nil && c.Password != "" && strings.Contains(value, c.Password) {
		return ""
	}
	return value
}
