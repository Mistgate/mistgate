package telegram

import "strings"

// The words of the messages about the panel's proposals (a change the panel wants to make, or made itself). To the owner only,
// with a link to the screen where the decision is made: a proposal is never accepted from the chat, and there are no buttons.
// A message names the node and the subject's profile; the values of the change only for a kind whose values are public (a
// port), never the name of a REALITY target, and never an address of a server (there is none in a proposal).

// ProposalNews is what a message about a proposal is made from. From and To are set only when the kind's values are public.
type ProposalNews struct {
	ID, Kind string
	NodeID   string
	// SubjectID is the inbound the proposal is about; its profile gives the name in the message.
	SubjectID string
	From, To  string
	// Code is the outcome code of a failed proposal.
	Code string
}

// proposalWords is what the message says the panel does, in the three tenses of a message: wait (proposes), done (did it
// itself) and failed (could not). The node and the values come after it.
type proposalWords struct{ wait, done, failed string }

func proposalPhrases(l L, kind, profile string) proposalWords {
	switch kind {
	case "port_move":
		port := "“" + data(profile, 40) + "”"
		if profile == "" {
			return proposalWords{
				l.pick("move a port", "перенести порт", "迁移端口"),
				l.pick("moved a port", "перенесла порт", "已迁移端口"),
				l.pick("move a port", "перенести порт", "迁移端口"),
			}
		}
		portRu := "«" + data(profile, 40) + "»"
		portZh := "「" + data(profile, 40) + "」"
		return proposalWords{
			l.pick("move port "+port, "перенести порт "+portRu, "迁移端口"+portZh),
			l.pick("moved port "+port, "перенесла порт "+portRu, "已迁移端口"+portZh),
			l.pick("move port "+port, "перенести порт "+portRu, "迁移端口"+portZh),
		}
	case "reality_target":
		return proposalWords{
			l.pick("change the REALITY target", "сменить цель REALITY", "更换 REALITY 目标"),
			l.pick("changed the REALITY target", "сменила цель REALITY", "已更换 REALITY 目标"),
			l.pick("change the REALITY target", "сменить цель REALITY", "更换 REALITY 目标"),
		}
	case "relay_leg":
		return proposalWords{
			l.pick("switch a relay leg", "переключить плечо реле", "切换中转链路"),
			l.pick("switched a relay leg", "переключила плечо реле", "已切换中转链路"),
			l.pick("switch a relay leg", "переключить плечо реле", "切换中转链路"),
		}
	}
	return proposalWords{
		l.pick("make a change", "внести изменение", "做出更改"),
		l.pick("made a change", "внесла изменение", "已做出更改"),
		l.pick("make a change", "внести изменение", "做出更改"),
	}
}

// proposalValues is " · 8443 → 2087", or "" when the kind keeps its values to itself.
func proposalValues(n ProposalNews) string {
	if n.From == "" && n.To == "" {
		return ""
	}
	return " · " + data(n.From, 40) + " → " + data(n.To, 40)
}

// proposalWhere is the node of the proposal in the sentence ("on de1"), or "".
func proposalWhere(l L, node string) string {
	if node == "" {
		return ""
	}
	return l.pick(" on ", " на ", " · ") + data(node, 40)
}

// proposalWaitingText: the panel proposes; the owner decides in the admin.
func proposalWaitingText(l L, n ProposalNews, node, profile, adminURL string) string {
	w := proposalPhrases(l, n.Kind, profile)
	return join(
		"<b>"+l.pick("The panel proposes: ", "Панель предлагает: ", "面板建议：")+w.wait+proposalWhere(l, node)+proposalValues(n)+"</b>",
		l.pick("Nothing changes until you accept.", "Пока ты не согласишься, ничего не изменится.", "在你接受之前不会有任何改动。"),
		link(adminURL, "proposals/"+n.ID, l.pick("Open the proposal", "Открыть предложение", "打开提案")),
	)
}

// proposalAppliedText: the panel did it itself (only that is told; what the owner accepted he knows).
func proposalAppliedText(l L, n ProposalNews, node, profile, adminURL string) string {
	w := proposalPhrases(l, n.Kind, profile)
	title := l.pick("The panel "+w.done+proposalWhere(l, node)+" by itself", "Панель "+w.done+proposalWhere(l, node)+" сама", "面板已自行"+strings.TrimPrefix(w.done, "已")+proposalWhere(l, node))
	return join(
		"<b>"+title+proposalValues(n)+"</b>",
		link(adminURL, "proposals/"+n.ID, l.pick("Open the proposal", "Открыть предложение", "打开提案")),
	)
}

// proposalFailedText: the change did not happen; the line under it says why when the code is one the panel knows.
func proposalFailedText(l L, n ProposalNews, node, profile, adminURL string) string {
	w := proposalPhrases(l, n.Kind, profile)
	var why string
	switch n.Code {
	case "node_offline":
		why = l.pick("The node did not answer.", "Нода не отвечала.", "节点没有响应。")
	case "node_rejected":
		why = l.pick("The node did not accept the new value; everything stayed as it was.", "Нода не приняла новое значение, всё осталось как было.", "节点未接受新值，一切保持原样。")
	case "interrupted":
		why = l.pick("The change did not finish in time.", "Изменение не завершилось вовремя.", "更改没有及时完成。")
	}
	return join(
		"<b>"+l.pick("Failed: ", "Не удалось: ", "未能完成：")+w.failed+proposalWhere(l, node)+proposalValues(n)+"</b>",
		why,
		link(adminURL, "proposals/"+n.ID, l.pick("Open the proposal", "Открыть предложение", "打开提案")),
	)
}
