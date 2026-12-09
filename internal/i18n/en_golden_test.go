package i18n

import "testing"

// goldenEN pins the English text to the exact wording the bot used before
// translations were added. English users must see no change: edit this only
// when the English wording is changed on purpose.
var goldenEN = []struct{ key, want string }{
	{"cmd.link.desc", "Link your Discord account to your HolyArrs user"},
	{"cmd.unlink.desc", "Remove your HolyArrs link"},
	{"cmd.whoami.desc", "Show which HolyArrs user you are linked to"},
	{"cmd.link_admin.desc", "Manage links"},
	{"cmd.link_admin.list.desc", "Show who is linked"},
	{"cmd.link_admin.remove.desc", "Remove a member's HolyArrs link"},
	{"cmd.link_admin.remove.opt.member.desc", "The member to unlink"},
	{"cmd.dashboard.desc", "Manage the dashboard"},
	{"cmd.dashboard.refresh.desc", "Refresh the dashboard tiles now"},
	{"cmd.status.desc", "Your requests that are in progress"},
	{"cmd.search.desc", "Search for a movie, show or album"},
	{"cmd.search.opt.query.desc", "What to look for"},
	{"cmd.request.desc", "Request a movie, show or album"},
	{"cmd.request.opt.title.desc", "The title you want"},
	{"cmd.privacy.desc", "Choose what the bot shows and sends you"},
	{"cmd.privacy.opt.show_watching.desc", "Show my name on the dashboard and Top watchers"},
	{"cmd.privacy.opt.alerts.desc", "Message me when a request of mine is approved, declined or available"},
	{"cmd.random.desc", "A random movie or show from the library"},
	{"cmd.random.opt.kind.desc", "Only movies or only shows"},
	{"cmd.leaderboard.desc", "Who watched the most"},
	{"cmd.leaderboard.opt.period.desc", "This week (the default) or all time"},
	{"linking.admin_only", "Only admins can use this command."},
	{"linking.unsupported", "Linking needs a newer HolyArrs. Ask the server owner to update."},
	{"linking.where_to_enter", "My account → Linked plugins"},
	{"linking.dm_welcome", "You are now linked to HolyArrs as **%s**. Run /whoami to check, /privacy to choose whether your name shows next to what you watch, or /unlink to undo it.\nI will message you here when a request of yours is approved, declined or available. /privacy alerts:off turns these messages off."},
	{"linking.error_retry", "Something went wrong on my side. Try /link again in a minute."},
	{"linking.already_linked", "You are already linked to **%s**. Run /unlink first if you want to link a different HolyArrs user."},
	{"linking.code_head", "Your link code: `%s`"},
	{"linking.code_expires", "It expires %s."},
	{"linking.code_tail", "Keep the code to yourself."},
	{"linking.code_steps_button", "1. Press **%s** below and sign in if asked. HolyArrs shows the code filled in: check it and confirm. You can also open %s and type this code.\n2. I will message you here on Discord once the link is confirmed."},
	{"linking.code_steps_manual", "1. Sign in to HolyArrs.\n2. Open %s and type this code.\n3. I will message you here on Discord once the link is confirmed."},
	{"linking.button_open", "Link in HolyArrs"},
	{"linking.unlink_not_linked", "You are not linked. Run /link to link."},
	{"linking.unlink_had_pending", "You were not linked yet. I stopped waiting for your link code. If you still type it in HolyArrs before it expires, you will be linked."},
	{"linking.unlink_failed", "I could not remove your link. Try /unlink again in a minute."},
	{"linking.unlink_done_name", "You are no longer linked to **%s**, here and in HolyArrs."},
	{"linking.whoami_not_linked", "You are not linked. Run /link, then type the code in HolyArrs under %s."},
	{"linking.whoami_pending", "You are not linked yet. Your code expires %s: type it in HolyArrs under %s."},
	{"linking.whoami_linked", "You are linked to HolyArrs as **%s**."},
	{"linking.whoami_linked_since", "You are linked to HolyArrs as **%s** since <t:%d:D>."},
	{"linking.ha_busy", "HolyArrs is busy right now. Try again in a minute."},
	{"linking.ha_forbidden", "HolyArrs did not let me do that. Ask the server owner to check the plugin's permissions."},
	{"linking.ha_unreachable", "I could not reach HolyArrs. Try again in a minute."},
	{"requests.not_linked", "You haven't linked your HolyArrs account yet. Run /link to connect it, then try again."},
	{"requests.limit", "You've reached your request limit."},
	{"requests.limit_wait", "You've reached your request limit. You can ask again %s."},
	{"requests.expired", "That search has expired. Search again with /search."},
	{"requests.not_yours", "Only the member who ran this search can use its buttons."},
	{"requests.disabled", "Requests are turned off on this server."},
	{"requests.trouble", "Something went wrong talking to HolyArrs. Try again in a bit."},
	{"requests.forbidden", "HolyArrs didn't allow that."},
	{"requests.busy", "HolyArrs is busy right now. Try again in a minute."},
	{"requests.in_library", "That's already in the library."},
	{"requests.privacy_save_err", "Couldn't save that. Try again in a bit."},
	{"requests.outcome.pending", "Requested %s. It is waiting for approval."},
	{"requests.dm.approved", "Your request for %s was approved."},
	{"requests.dm.fallback_title", "a title"},
	{"requests.status.none", "Nothing is in progress."},
	{"requests.search.footer", "Buttons work for 15 minutes."},
	{"fun.empty", "There is nothing in the library to pick from yet."},
	{"fun.failed", "HolyArrs did not answer. Try again in a moment."},
	{"fun.none_ready", "I did not land on a title that is ready to watch. Try again."},
	{"dashboard.nothing_here", "Nothing here yet."},
	{"dashboard.refresh_done", "Dashboard refreshed."},
	{"announce.ready_dm", "%s is now available."},
	{"announce.ready_fallback", "A title you asked for"},
	{"staff.no_details", "HolyArrs gave no details."},
}

func TestEnglishGolden(t *testing.T) {
	for _, g := range goldenEN {
		if got := catalogs[EN][g.key]; got != g.want {
			t.Errorf("en %q = %q, want %q", g.key, got, g.want)
		}
	}
}
