package entry

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxAckRunes = 120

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
	if t == "" || utf8.RuneCountInString(t) > maxAckRunes || strings.ContainsAny(t, "?`<>👍👌✅✔☑🆗🚀") {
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
