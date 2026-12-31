// Package mail renders plain-text and HTML transactional email templates
// using dynamic site branding, localization, timezone, and currency settings.
package mail

import (
	"bytes"
	"errors"
	"fmt"
	htmltpl "html/template"
	"strings"
	texttpl "text/template"
	"time"
	_ "time/tzdata"

	"ds-panel/internal/site"
)

const (
	TemplateWelcome       = "welcome"
	TemplatePasswordReset = "password_reset"
	TemplateOrderNotice   = "order_notice"
)

// ErrInvalidTemplate is returned when an unsupported template identifier is requested.
var ErrInvalidTemplate = errors.New("invalid mail template")

// Message holds the rendered subject, plain-text body, and HTML body.
type Message struct {
	Subject string `json:"subject"`
	Text    string `json:"text"`
	HTML    string `json:"html"`
}

// SiteContext provides site settings and rendering context for an email.
type SiteContext struct {
	Settings  site.Settings
	Origin    string
	LogoIsSVG bool
}

// TemplateData holds dynamic fields for rendering a transactional template.
type TemplateData struct {
	RecipientName  string
	RecipientEmail string
	ActionURL      string
	ResetCode      string
	ExpiresMinutes int
	OrderNo        string
	ProductName    string
	Amount         string
	OccurredAt     time.Time
}

// NormalizeTemplate maps accepted template identifiers to canonical names.
func NormalizeTemplate(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", TemplateWelcome:
		return TemplateWelcome, true
	case TemplatePasswordReset, "password-reset", "reset", "recover":
		return TemplatePasswordReset, true
	case TemplateOrderNotice, "order-notice", "order":
		return TemplateOrderNotice, true
	default:
		return "", false
	}
}

type viewModel struct {
	Lang            string
	SiteName        string
	Subtitle        string
	LogoURL         string
	Footer          string
	ICP             string
	Contacts        []contactItem
	Heading         string
	Greeting        string
	Paragraphs      []string
	HighlightLabel  string
	HighlightValue  string
	ActionLabel     string
	ActionURL       string
	Details         []detailRow
	TimeLabel       string
	FormattedTime   string
	Notice          string
}

type contactItem struct {
	Label string
	Value string
}

type detailRow struct {
	Label string
	Value string
}

var (
	parsedHTMLTemplate = htmltpl.Must(htmltpl.New("mail.html").Parse(htmlLayout))
	parsedTextTemplate = texttpl.Must(texttpl.New("mail.txt").Parse(textLayout))
)

// PreviewData constructs safe sample values for administrator mail previews.
func PreviewData(templateName string, ctx SiteContext, now time.Time) TemplateData {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	base := safeBaseURL(ctx.Origin)
	action := base + "/home"
	if templateName == TemplatePasswordReset {
		action = base + "/recover"
	} else if templateName == TemplateOrderNotice {
		action = base + "/orders"
	}
	return TemplateData{
		RecipientName:  "示例用户",
		RecipientEmail: "member@example.invalid",
		ActionURL:      action,
		ResetCode:      "DEMO-RESET-CODE",
		ExpiresMinutes: 15,
		OrderNo:        "ORD-20261231-0001",
		ProductName:    "通用云服务器 · 月付",
		Amount:         "99.00",
		OccurredAt:     now,
	}
}

// Render builds subject, plain text, and escaped HTML bodies for templateName.
func Render(templateName string, ctx SiteContext, data TemplateData) (Message, error) {
	canon, ok := NormalizeTemplate(templateName)
	if !ok {
		return Message{}, ErrInvalidTemplate
	}

	s := ctx.Settings
	siteName := strings.TrimSpace(s.Name)
	if siteName == "" {
		siteName = site.DefaultName
	}
	lang := s.Language
	if lang != "zh-CN" && lang != "zh-TW" {
		lang = site.DefaultLanguage
	}
	tzName := strings.TrimSpace(s.Timezone)
	if tzName == "" {
		tzName = site.DefaultTimezone
	}
	loc, err := time.LoadLocation(tzName)
	if err != nil {
		tzName = site.DefaultTimezone
		loc, err = time.LoadLocation(tzName)
		if err != nil {
			tzName = "UTC"
			loc = time.UTC
		}
	}

	occurred := data.OccurredAt
	if occurred.IsZero() {
		occurred = time.Now().UTC()
	}
	localTime := occurred.In(loc)
	formattedTime := fmt.Sprintf("%s (%s)", localTime.Format("2006-01-02 15:04:05 MST"), tzName)

	// SVG support in mail clients is poor: only embed raster Logo images in HTML mail,
	// and always keep the site name visible as alt text and fallback heading.
	logoURL := ""
	if s.LogoLight != "" && !ctx.LogoIsSVG {
		if base := safeBaseURL(ctx.Origin); base != "" {
			logoURL = base + s.LogoLight
		} else {
			logoURL = s.LogoLight
		}
	}

	symbol := strings.TrimSpace(s.CurrencySymbol)
	if symbol == "" {
		symbol = site.DefaultCurrencySymbol(s.Currency)
	}

	recipient := strings.TrimSpace(data.RecipientName)
	if recipient == "" {
		recipient = strings.TrimSpace(data.RecipientEmail)
	}
	if recipient == "" {
		recipient = "用户"
	}

	actionURL := safeActionURL(data.ActionURL, ctx.Origin)

	var contacts []contactItem
	if v := strings.TrimSpace(s.ContactEmail); v != "" {
		contacts = append(contacts, contactItem{Label: "客服邮箱", Value: v})
	}
	if v := strings.TrimSpace(s.ContactQQ); v != "" {
		contacts = append(contacts, contactItem{Label: "QQ群", Value: v})
	}
	if v := strings.TrimSpace(s.ContactTelegram); v != "" {
		contacts = append(contacts, contactItem{Label: "电报账号", Value: v})
	}
	if v := strings.TrimSpace(s.ContactPhone); v != "" {
		contacts = append(contacts, contactItem{Label: "联系电话", Value: v})
	}

	vm := viewModel{
		Lang:          lang,
		SiteName:      siteName,
		Subtitle:      strings.TrimSpace(s.Subtitle),
		LogoURL:       logoURL,
		Footer:        strings.TrimSpace(s.Footer),
		ICP:           strings.TrimSpace(s.ICP),
		Contacts:      contacts,
		Greeting:      fmt.Sprintf("%s，您好：", recipient),
		FormattedTime: formattedTime,
	}

	var subject string
	switch canon {
	case TemplateWelcome:
		subject = fmt.Sprintf("欢迎加入 %s", siteName)
		vm.Heading = fmt.Sprintf("欢迎加入 %s", siteName)
		vm.Paragraphs = []string{
			fmt.Sprintf("您的 %s 账号已准备就绪，现在可以登录用户中心查看服务、订单与账务记录。", siteName),
		}
		if data.RecipientEmail != "" {
			vm.Details = append(vm.Details, detailRow{Label: "注册邮箱", Value: data.RecipientEmail})
		}
		vm.TimeLabel = "发送时间"
		if actionURL != "" {
			vm.ActionLabel = "前往用户中心"
			vm.ActionURL = actionURL
		}
		vm.Notice = "如果这不是您的本人操作，请及时联系站点客服。"

	case TemplatePasswordReset:
		subject = fmt.Sprintf("[%s] 找回密码确认", siteName)
		vm.Heading = "找回密码确认"
		expires := data.ExpiresMinutes
		if expires <= 0 {
			expires = 15
		}
		vm.Paragraphs = []string{
			fmt.Sprintf("我们收到了重置您 %s 账号密码的请求。请在 %d 分钟内完成密码重置。", siteName, expires),
		}
		if code := strings.TrimSpace(data.ResetCode); code != "" {
			vm.HighlightLabel = "恢复令牌"
			vm.HighlightValue = code
		}
		if data.RecipientEmail != "" {
			vm.Details = append(vm.Details, detailRow{Label: "目标账号", Value: data.RecipientEmail})
		}
		vm.Details = append(vm.Details, detailRow{Label: "有效期", Value: fmt.Sprintf("%d 分钟", expires)})
		vm.TimeLabel = "请求时间"
		if actionURL != "" {
			vm.ActionLabel = "前往重置密码"
			vm.ActionURL = actionURL
		}
		vm.Notice = "如果非本人发起，请忽略此邮件并尽快检查账号安全。"

	case TemplateOrderNotice:
		orderNo := strings.TrimSpace(data.OrderNo)
		if orderNo == "" {
			orderNo = "ORD-0000"
		}
		amountStr := strings.TrimSpace(data.Amount)
		if amountStr == "" {
			amountStr = "0.00"
		}
		formattedAmount := symbol + amountStr
		if strings.TrimSpace(s.Currency) != "" {
			formattedAmount = fmt.Sprintf("%s%s (%s)", symbol, amountStr, strings.TrimSpace(s.Currency))
		}
		subject = fmt.Sprintf("[%s] 订单通知 %s", siteName, orderNo)
		vm.Heading = "订单状态通知"
		vm.Paragraphs = []string{
			fmt.Sprintf("您在 %s 的订单信息已更新，以下是本次订单摘要：", siteName),
		}
		vm.Details = append(vm.Details, detailRow{Label: "订单编号", Value: orderNo})
		if prod := strings.TrimSpace(data.ProductName); prod != "" {
			vm.Details = append(vm.Details, detailRow{Label: "商品名称", Value: prod})
		}
		vm.Details = append(vm.Details, detailRow{Label: "订单金额", Value: formattedAmount})
		vm.TimeLabel = "通知时间"
		if actionURL != "" {
			vm.ActionLabel = "查看订单详情"
			vm.ActionURL = actionURL
		}
		vm.Notice = "如需核对账单或交付进度，请登录用户中心查看。"
	}

	var textBuf bytes.Buffer
	if err := parsedTextTemplate.Execute(&textBuf, vm); err != nil {
		return Message{}, err
	}
	var htmlBuf bytes.Buffer
	if err := parsedHTMLTemplate.Execute(&htmlBuf, vm); err != nil {
		return Message{}, err
	}

	return Message{
		Subject: subject,
		Text:    strings.TrimSpace(textBuf.String()),
		HTML:    strings.TrimSpace(htmlBuf.String()),
	}, nil
}

func safeBaseURL(origin string) string {
	o := strings.TrimRight(strings.TrimSpace(origin), "/")
	if strings.HasPrefix(o, "https://") || strings.HasPrefix(o, "http://") {
		return o
	}
	return ""
}

func safeActionURL(raw, origin string) string {
	u := strings.TrimSpace(raw)
	if strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://") {
		return u
	}
	if strings.HasPrefix(u, "/") {
		if base := safeBaseURL(origin); base != "" {
			return base + u
		}
	}
	return ""
}

const textLayout = `{{.SiteName}}{{if .Subtitle}} — {{.Subtitle}}{{end}}
========================================

{{.Heading}}

{{.Greeting}}
{{range .Paragraphs}}
{{.}}
{{end}}{{if .HighlightValue}}
{{.HighlightLabel}}：{{.HighlightValue}}
{{end}}{{range .Details}}
- {{.Label}}：{{.Value}}{{end}}
- {{.TimeLabel}}：{{.FormattedTime}}
{{if .ActionURL}}
{{.ActionLabel}}：{{.ActionURL}}
{{end}}
{{.Notice}}

----------------------------------------
{{if .Footer}}{{.Footer}}
{{end}}{{if .ICP}}{{.ICP}}
{{end}}{{range .Contacts}}{{.Label}}：{{.Value}}
{{end}}`

const htmlLayout = `<!doctype html>
<html lang="{{.Lang}}">
<head>
<meta charset="UTF-8" />
<meta name="viewport" content="width=device-width, initial-scale=1.0" />
<title>{{.Heading}} - {{.SiteName}}</title>
</head>
<body style="margin:0;padding:24px 12px;background-color:#F4F6F8;color:#0F1B33;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI','PingFang SC','Microsoft YaHei',sans-serif;">
  <table role="presentation" cellpadding="0" cellspacing="0" width="100%" style="max-width:580px;margin:0 auto;background-color:#FFFFFF;border-radius:16px;border:1px solid #E3E8F0;overflow:hidden;">
    <tr>
      <td style="padding:24px 28px 18px;border-bottom:1px solid #EDF1F7;">
        <table role="presentation" cellpadding="0" cellspacing="0">
          <tr>
            {{if .LogoURL}}<td style="padding-right:12px;vertical-align:middle;"><img src="{{.LogoURL}}" alt="{{.SiteName}}" style="max-height:36px;max-width:160px;display:block;border:0;" /></td>{{end}}
            <td style="vertical-align:middle;">
              <div style="font-size:18px;font-weight:700;color:#0F1B33;line-height:1.3;">{{.SiteName}}</div>
              {{if .Subtitle}}<div style="font-size:12px;color:#5A6578;margin-top:2px;">{{.Subtitle}}</div>{{end}}
            </td>
          </tr>
        </table>
      </td>
    </tr>
    <tr>
      <td style="padding:24px 28px;">
        <h1 style="margin:0 0 14px;font-size:20px;line-height:1.4;color:#0F1B33;">{{.Heading}}</h1>
        <p style="margin:0 0 12px;font-size:14px;line-height:1.7;color:#1F2937;">{{.Greeting}}</p>
        {{range .Paragraphs}}<p style="margin:0 0 12px;font-size:14px;line-height:1.7;color:#334155;">{{.}}</p>{{end}}
        {{if .HighlightValue}}
        <div style="margin:16px 0;padding:14px 16px;background-color:#F4F6F8;border:1px solid #DCE4F0;border-radius:12px;">
          <div style="font-size:12px;color:#5A6578;margin-bottom:4px;">{{.HighlightLabel}}</div>
          <div style="font-size:18px;font-weight:700;letter-spacing:0.06em;color:#336AB5;font-family:ui-monospace,SFMono-Regular,Menlo,monospace;">{{.HighlightValue}}</div>
        </div>
        {{end}}
        <table role="presentation" cellpadding="0" cellspacing="0" width="100%" style="margin:16px 0;border-collapse:collapse;">
          {{range .Details}}
          <tr>
            <td style="padding:6px 0;font-size:13px;color:#5A6578;width:96px;vertical-align:top;">{{.Label}}</td>
            <td style="padding:6px 0;font-size:13px;color:#0F1B33;font-weight:500;">{{.Value}}</td>
          </tr>
          {{end}}
          <tr>
            <td style="padding:6px 0;font-size:13px;color:#5A6578;width:96px;vertical-align:top;">{{.TimeLabel}}</td>
            <td style="padding:6px 0;font-size:13px;color:#0F1B33;">{{.FormattedTime}}</td>
          </tr>
        </table>
        {{if .ActionURL}}
        <div style="margin:22px 0 8px;">
          <a href="{{.ActionURL}}" style="display:inline-block;padding:10px 22px;background-color:#336AB5;color:#FFFFFF;text-decoration:none;border-radius:999px;font-size:14px;font-weight:600;">{{.ActionLabel}}</a>
        </div>
        {{end}}
        <p style="margin:18px 0 0;font-size:12px;line-height:1.6;color:#64748B;">{{.Notice}}</p>
      </td>
    </tr>
    <tr>
      <td style="padding:18px 28px;background-color:#F8FAFC;border-top:1px solid #EDF1F7;font-size:12px;line-height:1.7;color:#64748B;">
        {{if .Footer}}<div>{{.Footer}}</div>{{end}}
        {{if .ICP}}<div>{{.ICP}}</div>{{end}}
        {{if .Contacts}}
        <div style="margin-top:6px;">
          {{range $i, $c := .Contacts}}{{if $i}} · {{end}}{{$c.Label}}：{{$c.Value}}{{end}}
        </div>
        {{end}}
      </td>
    </tr>
  </table>
</body>
</html>`
