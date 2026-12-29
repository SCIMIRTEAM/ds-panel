package identity

var operations = map[string]operation{
	"account.register":  {"public", false, (*request).register},
	"recovery.complete": {"public", false, (*request).recoverPassword},
	"account.read":      {"account.read", false, (*request).me},
	"account.profile":   {"account.write", false, (*request).profile},
	"account.password":  {"account.write", false, (*request).password},
	"account.theme":     {"account.write", false, (*request).theme},
	"session.logout":    {"account.write", false, (*request).logout},
	"sessions.read":     {"account.read", false, (*request).sessions},
	"session.revoke":    {"account.write", false, (*request).revoke},
}
