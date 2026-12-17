package engine

import (
	"testing"
)

// navigator.webdriver가 언제 참이 되는지 실측합니다.
//
// WebDriver 명세는 "원격 제어 중"이면 참으로 보고하도록 요구하지만, Chrome이
// 정확히 어떤 조건에서 그렇게 판단하는지는 문서만으로 알 수 없습니다.
// 헤드리스 때문인지, CDP 부착 때문인지, 특정 플래그 때문인지를 갈라야
// 대응 방법이 나옵니다.

// TestWebdriverFlagAcrossConfigs는 설정별로 navigator.webdriver 값을 잽니다.
//
// 실패시키지 않습니다. 목적은 원인을 특정하는 것입니다.
func TestWebdriverFlagAcrossConfigs(t *testing.T) {
	cases := []struct {
		name string
		opts Options
	}{
		{"headless", Options{Headless: true}},
		{"headful", Options{Headless: false}},
		{
			// 널리 쓰이는 억제 플래그. 실제로 듣는지 확인합니다.
			"headless_automation_controlled_off",
			Options{Headless: true, ExtraArgs: []string{
				"--disable-blink-features=AutomationControlled",
			}},
		},
		{
			"headful_automation_controlled_off",
			Options{Headless: false, ExtraArgs: []string{
				"--disable-blink-features=AutomationControlled",
			}},
		},
	}

	type row struct {
		name       string
		webdriver  any
		descriptor any
	}
	var rows []row

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := captureWith(t, "webdriver/"+tc.name, tc.opts)
			r := row{
				name:       tc.name,
				webdriver:  c.JS.Probes["navigator.webdriver"],
				descriptor: c.JS.Probes["webdriver.descriptor"],
			}
			rows = append(rows, r)
			t.Logf("navigator.webdriver=%v  descriptor=%v", r.webdriver, r.descriptor)
		})
	}

	t.Log("")
	t.Log("=== navigator.webdriver 실측 ===")
	t.Logf("%-38s %-10s %s", "설정", "webdriver", "descriptor")
	for _, r := range rows {
		t.Logf("%-38s %-10v %v", r.name, r.webdriver, r.descriptor)
	}
}

// TestStealthArgsSuppressWebdriver는 엔진의 기본 설정에서
// navigator.webdriver가 거짓이고, 그것이 JS 셰임이 아니라 네이티브
// 동작임을 확인합니다.
//
// 대조군으로 스텔스 플래그를 끈 경우도 함께 재서, 이 검사가 우연히
// 통과하는 것이 아님을 보장합니다.
func TestStealthArgsSuppressWebdriver(t *testing.T) {
	on := captureWith(t, "스텔스 플래그 켬", Options{Headless: true})
	if v := on.JS.Probes["navigator.webdriver"]; v != false {
		t.Errorf("기본 설정에서 navigator.webdriver = %v, want false", v)
	}
	// 네이티브 getter가 유지되어야 합니다. js-getter면 셰임이라 더 나쁩니다.
	if v := on.JS.Probes["webdriver.descriptor"]; v != "native-getter" {
		t.Errorf("descriptor = %v, want native-getter", v)
	}

	off := captureWith(t, "스텔스 플래그 끔", Options{Headless: true, NoStealthArgs: true})
	if v := off.JS.Probes["navigator.webdriver"]; v != true {
		t.Errorf("대조군에서 navigator.webdriver = %v, want true "+
			"(참이 아니라면 이 검사가 아무것도 증명하지 못함)", v)
	}
	t.Log("스텔스 플래그가 실제로 원인을 제거함이 대조로 확인됨")
}
