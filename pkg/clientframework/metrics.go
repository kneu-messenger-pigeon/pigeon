package clientframework

import "github.com/VictoriaMetrics/metrics"

var (
	loginCount  = metrics.NewCounter(`login_count`)
	logoutCount = metrics.NewCounter(`logout_count`)

	userCount = metrics.NewCounter(`user_count`)

	scoreChangesSendCount = metrics.NewCounter(`score_changes_send_count`)

	// what became of the confirmation codes users sent: a login of other chat is a login link that
	// someone passed to another student, or a student with two Telegram accounts
	loginConfirmedCount   = metrics.NewCounter(`login_confirm_count{result="confirmed"}`)
	loginNotFoundCount    = metrics.NewCounter(`login_confirm_count{result="not_found"}`)
	loginOfOtherChatCount = metrics.NewCounter(`login_confirm_count{result="other_chat"}`)

	welcomeAuthorizedActionErrorCount = metrics.NewCounter(`error_count{type="WelcomeAuthorizedAction"}`)
	scoreChangeActionErrorCount       = metrics.NewCounter(`error_count{type="ScoreChangeAction"}`)

	scoreApiGetScoreAfterChangeErrorCount = metrics.NewCounter(`error_count{type="ScoreApiGetScoreAfterReceiveChange"}`)
)
