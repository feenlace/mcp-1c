package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type passportRoundTrip func(*http.Request) (*http.Response, error)

func (f passportRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestPassportFailurePrivacyAndPartialSources(t *testing.T) {
	const secrets = "private-host-passport.invalid 192.0.2.231 /secret/passport/root password-PASSPORT-unique"
	for _, probe := range []struct {
		name   string
		status int
		body   string
		err    error
		want   string
	}{
		{"denied", 403, `{"error":"` + secrets + `"}`, nil, "denied"},
		{"old", 404, `{"error":"` + secrets + `"}`, nil, "unsupported"},
		{"malformed", 200, `{"version":"` + secrets + `"`, nil, "unavailable"},
		{"native", 500, `{"error":"` + secrets + `"}`, nil, "unavailable"},
		{"network", 0, "", errors.New(secrets), "unavailable"},
		{"timeout", 0, "", context.DeadlineExceeded, "timeout"},
		{"cancelled", 0, "", context.Canceled, "cancelled"},
	} {
		t.Run(probe.name, func(t *testing.T) {
			logs := captureSlog(t)
			slog.Error("passport capture control", "safe", "control")
			client := onec.NewClient("http://private-host-passport.invalid/secret/passport/root", "password-PASSPORT-unique", "password-PASSPORT-unique")
			client.HTTPClient.Transport = passportRoundTrip(func(r *http.Request) (*http.Response, error) {
				if strings.HasSuffix(r.URL.Path, "/configuration") {
					return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"name":"Fixture","version":"1.2.3","vendor":"FixtureVendor","platform_version":"8.3.27.2130","mode":"file"}`))}, nil
				}
				if probe.err != nil {
					return nil, probe.err
				}
				return &http.Response{StatusCode: probe.status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(probe.body))}, nil
			})
			pc := PassportContext{Mode: ModeLive, ProductVersion: "1.2.3", Edition: "Advanced", Transport: "polling", SourceRoot: "/secret/passport/root"}
			got, err := ReadEnvironmentPassport(context.Background(), client, pc)
			if err != nil || got.ConfigurationName != "Fixture" || got.ConfigurationStatus.Status != "available" || got.VersionStatus.Status != probe.want {
				t.Fatalf("partial %+v err=%v", got, err)
			}
			res, err := drive(t, NewEnvironmentPassportHandler(client, pc), `{}`)
			if err != nil || res.IsError {
				t.Fatalf("safe partial response %v", err)
			}
			data, _ := json.Marshal(got)
			captured := string(data) + resultText(t, res) + fmt.Sprint(*logs) + fmt.Sprint(err)
			for _, secret := range strings.Fields(secrets) {
				if strings.Contains(captured, secret) {
					t.Errorf("secret reached response/log: %q", secret)
				}
			}
			if len(*logs) != 1 {
				t.Fatalf("unexpected raw failure log: %+v", *logs)
			}
		})
	}
}
func TestPassportOfflineMakesZeroClientCalls(t *testing.T) {
	var calls int
	client := onec.NewClient("http://offline-must-not-call.invalid", "", "")
	client.HTTPClient.Transport = passportRoundTrip(func(*http.Request) (*http.Response, error) { calls++; return nil, errors.New("must not call") })
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "Configuration.xml"), []byte(`<MetaDataObject><Configuration><Properties><Name>OfflineFixture</Name><Version>1.0.0</Version><Vendor>Vendor</Vendor></Properties><ChildObjects/></Configuration></MetaDataObject>`), 0600)
	for _, c := range []*onec.Client{nil, client} {
		p, err := ReadEnvironmentPassport(context.Background(), c, PassportContext{Mode: ModeOffline, Edition: "Community", ProductVersion: "1.2.3", SourceRoot: root})
		if err != nil || p.ConfigurationName != "OfflineFixture" || p.ConfigurationStatus.Source != "dump_xml" || p.PlatformVersion != "" || p.ExtensionVersion != "" || p.Transport != "offline" {
			t.Fatalf("offline %+v %v", p, err)
		}
	}
	if calls != 0 {
		t.Fatalf("offline made %d calls", calls)
	}
}

func TestPassportOfflineHiddenXMLFields(t *testing.T) {
	const preamble = "Незаполненные значения недоступны."
	const version = "Версия конфигурации (`configuration_version`) указана в выгрузке, но скрыта в паспорте."
	const vendor = "Поставщик (`vendor`) указан в выгрузке, но скрыт в паспорте."
	for _, tc := range []struct {
		name, properties, notice, version, vendor string
		hidden                                    []string
	}{
		{"five_components", `<Version>11.5.12.73.4</Version><Vendor>ООО "Ромашка"</Vendor>`, version, "", `ООО "Ромашка"`, []string{"11.5.12.73.4"}},
		{"underscore", `<Version>3.0.150.25_1</Version><Vendor>ИП Иванов (ivanov.ru)</Vendor>`, version, "", "ИП Иванов (ivanov.ru)", []string{"3.0.150.25_1"}},
		{"qualifier_and_equals", `<Version>3.0.150.25 (доработанная)</Version><Vendor>=СофтСервис=</Vendor>`, version + " " + vendor, "", "", []string{"3.0.150.25 (доработанная)", "=СофтСервис="}},
		{"prefix_and_slash", `<Version>КОРП 3.0.1</Version><Vendor>ООО Рога/Копыта</Vendor>`, version + " " + vendor, "", "", []string{"КОРП 3.0.1", "ООО Рога/Копыта"}},
		{"vendor_only", `<Version>3.0.150.25</Version><Vendor>/synthetic/vendor-only</Vendor>`, vendor, "3.0.150.25", "", []string{"/synthetic/vendor-only", "vendor-only"}},
		{"absent", "", preamble, "", "", nil},
		{"empty", `<Version/><Vendor/>`, preamble, "", "", nil},
		{"whitespace", "<Version> \n </Version><Vendor> \t </Vendor>", preamble, "", "", nil},
		{"ordinary", `<Version>3.0.150.25</Version><Vendor>Vendor</Vendor>`, preamble, "3.0.150.25", "Vendor", nil},
		{"opaque_suffix", `<Version>V3.0.150.25+synthetic.opaque</Version><Vendor>Vendor</Vendor>`, preamble, "3.0.150.25", "Vendor", []string{"synthetic.opaque"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "Configuration.xml")
			writeXML := func(xml string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(xml), 0600); err != nil {
					t.Fatal("could not write configuration fixture")
				}
			}
			logs := captureSlog(t)
			pc := PassportContext{Mode: ModeOffline, SourceRoot: root, Edition: "Community"}
			var observed EnvironmentPassport
			var observedCalls int
			handler := NewObservedEnvironmentPassportHandler(nil, pc, func(_ context.Context, _ *mcp.CallToolRequest, _ *onec.Client, p EnvironmentPassport) {
				observed, observedCalls = p, observedCalls+1
			})
			check := func(notice string, want EnvironmentPassport, forbidden []string) {
				t.Helper()
				before := observedCalls
				res, err := drive(t, handler, `{}`)
				if err != nil || res == nil || res.IsError || len(res.Content) != 1 {
					t.Fatal("expected one successful passport content item")
				}
				body := resultText(t, res)
				beforeJSON, after, split := strings.Cut(body, "\n\n```json\n")
				payload, fence := strings.CutSuffix(after, "\n```")
				var parsed EnvironmentPassport
				if !split || !fence || strings.Count(body, "\n```") != 2 || json.Unmarshal([]byte(payload), &parsed) != nil || parsed != want {
					t.Fatal("passport JSON or source status changed")
				}
				var fields map[string]json.RawMessage
				if json.Unmarshal([]byte(payload), &fields) != nil {
					t.Fatal("could not read JSON fields")
				}
				if want.ConfigurationVersion == "" && fields["configuration_version"] != nil || want.Vendor == "" && fields["vendor"] != nil {
					t.Fatal("a suppressed field was present in JSON")
				}
				if observedCalls != before+1 || observed != want {
					t.Fatal("structured observation changed")
				}
				for _, hidden := range forbidden {
					if strings.Contains(body, hidden) || strings.Contains(fmt.Sprint(observed, *logs), hidden) {
						t.Fatal("suppressed XML content reached response, observer or log")
					}
				}
				if beforeJSON != "# Паспорт среды\n\n"+notice+" Статус относится к указанному источнику." {
					t.Errorf("unexpected passport preamble for valid JSON (want %q)", notice)
				}
			}
			want := EnvironmentPassport{Edition: "Community", Transport: "offline", ConfigurationName: "OfflineFixture", ConfigurationVersion: tc.version, Vendor: tc.vendor, ConfigurationStatus: PassportFieldStatus{Source: "dump_xml", Status: "available"}, VersionStatus: PassportFieldStatus{Source: "offline", Status: "unavailable", ActionCode: "check_declared_source_or_connection"}}
			broken := want
			broken.ConfigurationName, broken.ConfigurationVersion, broken.Vendor = "", "", ""
			broken.ConfigurationStatus = PassportFieldStatus{Source: "dump_xml", Status: "unavailable", ActionCode: "check_declared_source_or_connection"}
			if tc.name == "qualifier_and_equals" {
				check(preamble, broken, nil)
			}
			writeXML(`<MetaDataObject><Configuration><Properties><Name>OfflineFixture</Name>` + tc.properties + `</Properties><ChildObjects/></Configuration></MetaDataObject>`)
			check(tc.notice, want, tc.hidden)
			if tc.name == "qualifier_and_equals" {
				writeXML(`<MetaDataObject><Configuration><Properties><Vendor>=broken-xml-fixture=</Vendor>`)
				check(preamble, broken, []string{"broken-xml-fixture"})
				writeXML(`<MetaDataObject><Configuration><Properties><Name>OfflineFixture</Name><Version>3.0.150.25</Version><Vendor>Vendor</Vendor></Properties><ChildObjects/></Configuration></MetaDataObject>`)
				want.ConfigurationVersion, want.Vendor = "3.0.150.25", "Vendor"
				check(preamble, want, tc.hidden)
			}
		})
	}
}

func TestPassportLiveSuppressionRemainsIndistinguishable(t *testing.T) {
	const password = "4.5.6"
	const prefix = "# Паспорт среды\n\nНезаполненные значения недоступны. Статус относится к указанному источнику.\n\n```json\n"
	var baseline string
	for _, tc := range []struct {
		name, configName, version, vendor, wantVersion, wantVendor string
		versionHTTP                                                int
	}{
		{"missing", "LiveFixture", "", "", "", "", 200},
		{"invalid_without_match", "LiveFixture", "opaque-version", "/opaque-vendor", "", "", 200},
		{"invalid_with_match", "LiveFixture", "opaque-version-" + password, "/opaque-vendor-" + password, "", "", 200},
		{"valid_with_match", "LiveFixture", password, "Vendor " + password, "", "", 200},
		{"visible", "LiveFixture", "1.2.3", "Visible Vendor", "1.2.3", "Visible Vendor", 200},
		{"version_denied", "LiveFixture", "1.2.3", "Visible Vendor", "1.2.3", "Visible Vendor", 403},
		{"missing_name", "", "1.2.3", "Visible Vendor", "1.2.3", "Visible Vendor", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureSlog(t)
			conf, err := json.Marshal(onec.ConfigurationInfo{Name: tc.configName, Version: tc.version, Vendor: tc.vendor})
			if err != nil {
				t.Fatal("could not encode fixture")
			}
			client := onec.NewClient("http://fixture.invalid/hs/mcp-1c", "fixture", password, onec.WithPublicationScope())
			client.HTTPClient.Transport = passportRoundTrip(func(req *http.Request) (*http.Response, error) {
				status, body := tc.versionHTTP, `{"version":"0.4.11"}`
				if status != 200 {
					body = `{"error":"opaque-version-` + password + `"}`
				}
				if strings.HasSuffix(req.URL.Path, "/configuration") {
					status, body = 200, string(conf)
				}
				return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			var observed EnvironmentPassport
			handler := NewObservedEnvironmentPassportHandler(client, PassportContext{Mode: ModeLive, Transport: "http"}, func(_ context.Context, _ *mcp.CallToolRequest, _ *onec.Client, p EnvironmentPassport) {
				observed = p
			})
			result, err := drive(t, handler, `{}`)
			if err != nil || result == nil || result.IsError || len(result.Content) != 1 {
				t.Fatal("expected one successful passport content item")
			}
			body := resultText(t, result)
			want := EnvironmentPassport{Transport: "http", ConfigurationName: tc.configName, ConfigurationVersion: tc.wantVersion, Vendor: tc.wantVendor, ExtensionVersion: "0.4.11", ConfigurationStatus: PassportFieldStatus{Source: "live_configuration", Status: "available"}, VersionStatus: PassportFieldStatus{Source: "live_extension", Status: "available"}}
			if tc.versionHTTP == 403 {
				want.ExtensionVersion = ""
				want.VersionStatus = PassportFieldStatus{Source: "live_extension", Status: "denied", ActionCode: "check_current_read_rights"}
			}
			if tc.configName == "" {
				want.ConfigurationStatus = PassportFieldStatus{Source: "live_configuration", Status: "unavailable", ActionCode: "check_declared_source_or_connection"}
			}
			if body != prefix+readableJSON(want)+"\n```" || observed != want {
				t.Fatal("live public content or observer payload changed")
			}
			if tc.name == "missing" {
				baseline = body
			} else if tc.wantVersion == "" && body != baseline {
				t.Fatal("live suppression became distinguishable from missing fields")
			}
			captured := body + fmt.Sprint(observed, *logs)
			for _, forbidden := range []string{password, "opaque-version", "opaque-vendor", "скрыт"} {
				if strings.Contains(captured, forbidden) {
					t.Fatal("live response, observation or diagnostics disclosed a suppressed field")
				}
			}
		})
	}
}

func TestPassportVersionsNeverEchoOpaqueSuffixes(t *testing.T) {
	const suffix = "gate-a-private-host.invalid.password-GATEA-unique"
	client := onec.NewClient("http://fixture", "", "")
	client.HTTPClient.Transport = passportRoundTrip(func(r *http.Request) (*http.Response, error) {
		body := `{"version":"0.4.9-` + suffix + `"}`
		if strings.HasSuffix(r.URL.Path, "/configuration") {
			body = `{"name":"Fixture","version":"1.2.3+` + suffix + `","vendor":"Vendor","platform_version":"8.3.27.2130-` + suffix + `","mode":"file"}`
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	pc := PassportContext{Mode: ModeLive, ProductVersion: "v1.22.4-" + suffix, Edition: "Community", Transport: "http"}
	p, err := ReadEnvironmentPassport(context.Background(), client, pc)
	if err != nil || p.ExtensionVersion != "0.4.9" || p.ConfigurationVersion != "1.2.3" || p.PlatformVersion != "8.3.27.2130" || p.ProductVersion != "1.22.4" || p.VersionStatus.Status != "available" {
		t.Fatalf("numeric version semantics lost: %+v %v", p, err)
	}
	res, err := drive(t, NewEnvironmentPassportHandler(client, pc), `{}`)
	if err != nil || res.IsError {
		t.Fatalf("passport response: %+v %v", res, err)
	}
	for _, sentinel := range []string{suffix, "gate-a-private-host.invalid", "password-GATEA-unique"} {
		if strings.Contains(resultText(t, res), sentinel) {
			t.Fatalf("opaque sentinel exposed: %q", sentinel)
		}
	}
	for input, want := range map[string]string{"0.4.9": "0.4.9", "0.5.0-beta": "0.5.0", "v1.2.3+build": "1.2.3", "8.3.27.2130": "8.3.27.2130", "not-version": ""} {
		if got := safePassportVersion(input); got != want {
			t.Errorf("version %q = %q, want %q", input, got, want)
		}
	}
}

// The server-selected transport, never a worker's version claim, selects the namespace.
func TestPassportEPFVersionIsNotAnInstalledExtension(t *testing.T) {
	for _, tc := range []struct {
		name, transport, body, wantExtension, wantConnector, wantStatus string
		wantProtocol                                                    int
	}{
		{"epf", "epf", `{"version":"9.9.9","connector_version":"0.1.0+private-host.invalid","protocol":1}`, "", "0.1.0", "available", 1},
		{"http", "http", `{"version":"9.9.9","connector_version":[],"protocol":"unrelated"}`, "9.9.9", "", "available", 0},
		{"epf_cfe_claim_only", "epf", `{"version":"9.9.9"}`, "", "", "unavailable", 0},
		{"epf_unknown_protocol", "epf", `{"connector_version":"0.1.0","protocol":99}`, "", "", "unsupported", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := onec.NewClient("http://fixture", "", "")
			client.HTTPClient.Transport = passportRoundTrip(func(r *http.Request) (*http.Response, error) {
				body := tc.body
				if strings.HasSuffix(r.URL.Path, "/configuration") {
					body = `{"name":"Fixture"}`
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			p, err := ReadEnvironmentPassport(context.Background(), client, PassportContext{Mode: ModeLive, Transport: tc.transport})
			if err != nil {
				t.Fatal(err)
			}
			b, _ := json.Marshal(p)
			var fields map[string]any
			_ = json.Unmarshal(b, &fields)
			connector, _ := fields["native_connector_version"].(string)
			protocol, _ := fields["native_connector_protocol"].(float64)
			source := "live_extension"
			if tc.transport == "epf" {
				source = "live_connector"
			}
			if p.ExtensionVersion != tc.wantExtension || connector != tc.wantConnector || int(protocol) != tc.wantProtocol || p.VersionStatus.Status != tc.wantStatus || p.VersionStatus.Source != source {
				t.Fatalf("wrong version namespace/status: extension=%q connector=%q protocol=%v source=%q status=%q", p.ExtensionVersion, connector, protocol, p.VersionStatus.Source, p.VersionStatus.Status)
			}
			if strings.Contains(string(b), "private-host.invalid") {
				t.Fatal("opaque version suffix exposed")
			}
		})
	}
}
