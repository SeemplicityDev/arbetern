package entry

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxAckRunes   = 120
	approvalEmoji = "👍👌✅✔☑🆗🚀"
)

var (
	emojiCode     = regexp.MustCompile(`:[a-z0-9_+'-]+:`)
	approvalCodes = setOf("+1", "thumbsup", "ok_hand", "white_check_mark", "heavy_check_mark", "ballot_box_with_check", "ok", "rocket")
)

var thanksWords = setOf(
	"thanks", "thank", "thx", "thnx", "thanx", "ty", "tysm", "tyvm", "cheers", "appreciate", "appreciated",
	"grateful", "kudos", "bye", "goodbye", "cya", "danke", "merci", "gracias", "grazie", "obrigado", "obrigada",
	"תודה", "תודות", "תנקס", "ביי",
)

// Never add approvals (yes, ok, sure, lgtm, go): a reply dropped as thanks that was really a "yes" loses the request.
var thanksFiller = setOf(
	"you", "u", "so", "much", "very", "a", "lot", "lots", "many", "again", "all", "for", "now", "the", "your",
	"this", "that", "it", "s", "re", "is", "was", "really", "super", "big", "quick", "help", "great", "perfect",
	"awesome", "amazing", "nice", "cool", "excellent", "wonderful", "fantastic", "brilliant", "legend", "best",
	"guys", "team", "mate", "man", "buddy", "dude", "bro", "have", "good", "day", "weekend", "evening", "night",
	"exactly", "what", "i", "needed", "got", "beaucoup", "schön", "schon", "muchas", "mille",
	"רבה", "מאוד", "עזרת", "אחי", "אחלה", "מעולה", "אלוף", "אלופה", "ענק", "יפה", "על", "העזרה", "הכל", "לך", "לכם",
)

func setOf(words ...string) map[string]bool {
	m := make(map[string]bool, len(words))
	for _, w := range words {
		m[w] = true
	}
	return m
}

func onlyThanks(text string) bool {
	t := strings.TrimSpace(text)
	if t == "" || utf8.RuneCountInString(t) > maxAckRunes || strings.ContainsAny(t, "?`<>"+approvalEmoji) {
		return false
	}
	thanked := false
	for _, w := range strings.FieldsFunc(strings.ToLower(t), func(r rune) bool { return !unicode.IsLetter(r) }) {
		switch {
		case thanksWords[w]:
			thanked = true
		case !thanksFiller[w]:
			return false
		}
	}
	return thanked
}

func onlyEmoji(text string) bool {
	t := strings.TrimSpace(text)
	if t == "" || strings.ContainsAny(t, approvalEmoji) {
		return false
	}
	for _, code := range emojiCode.FindAllString(t, -1) {
		if approvalCodes[strings.Trim(code, ":")] {
			return false
		}
	}
	for _, r := range emojiCode.ReplaceAllString(t, "") {
		if !unicode.IsSpace(r) && !unicode.In(r, unicode.So, unicode.Sk, unicode.Mn) && r != '\u200d' {
			return false
		}
	}
	return true
}
