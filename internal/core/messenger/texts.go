package messenger

import (
	"strings"
	"unicode"
)

// Sprachen der Nachrichten: de, en, ro, tr, mk (Rückfall de).
var langs = []string{"de", "en", "ro", "tr", "mk"}

// Lang: unterstützte Sprache oder „de“.
func Lang(l string) string {
	for _, x := range langs {
		if x == l {
			return l
		}
	}
	return "de"
}

func pick(m map[string]string, lang string) string {
	if v := m[Lang(lang)]; v != "" {
		return v
	}
	return m["de"]
}

// Texte der Hinweise: {type} = Art des Vorgangs, {link} = Adresse. Nie Titel, Namen oder Beschreibungen.
var noticeText = map[string]map[string]string{
	EventAssigned: {
		"de": "PDH: Zugewiesen an dich: {type}. {link}",
		"en": "PDH: Assigned to you: {type}. {link}",
		"ro": "PDH: Atribuit ție: {type}. {link}",
		"tr": "PDH: Size atandı: {type}. {link}",
		"mk": "PDH: Ви е доделено: {type}. {link}",
	},
	EventAlarm: {
		"de": "PDH: Neue Meldung: {type}. {link}",
		"en": "PDH: New report: {type}. {link}",
		"ro": "PDH: Raport nou: {type}. {link}",
		"tr": "PDH: Yeni bildirim: {type}. {link}",
		"mk": "PDH: Нов извештај: {type}. {link}",
	},
	EventDue: {
		"de": "PDH: Fällig: {type}. {link}",
		"en": "PDH: Due: {type}. {link}",
		"ro": "PDH: Scadent: {type}. {link}",
		"tr": "PDH: Süresi doldu: {type}. {link}",
		"mk": "PDH: Рок: {type}. {link}",
	},
	EventReply: {
		"de": "PDH: Neue Antwort zu deiner Meldung: {type}. {link}",
		"en": "PDH: New reply to your report: {type}. {link}",
		"ro": "PDH: Răspuns nou la raportul tău: {type}. {link}",
		"tr": "PDH: Bildiriminize yeni yanıt: {type}. {link}",
		"mk": "PDH: Нов одговор на вашата пријава: {type}. {link}",
	},
}

var typeLabels = map[string]map[string]string{
	"fault":            {"de": "Störung", "en": "Fault", "ro": "Defecțiune", "tr": "Arıza", "mk": "Дефект"},
	"ticket":           {"de": "Ticket", "en": "Ticket", "ro": "Tichet", "tr": "Bilet", "mk": "Тикет"},
	"task":             {"de": "Aufgabe", "en": "Task", "ro": "Sarcină", "tr": "Görev", "mk": "Задача"},
	"maintenance_task": {"de": "Wartungsauftrag", "en": "Maintenance order", "ro": "Ordin de mentenanță", "tr": "Bakım emri", "mk": "Налог за одржување"},
	"project":          {"de": "Projekt", "en": "Project", "ro": "Proiect", "tr": "Proje", "mk": "Проект"},
	"kvp":              {"de": "KVP-Vorschlag", "en": "Improvement idea", "ro": "Propunere de îmbunătățire", "tr": "İyileştirme önerisi", "mk": "Предлог за подобрување"},
	"infrastructure":   {"de": "Infrastruktur", "en": "Infrastructure", "ro": "Infrastructură", "tr": "Altyapı", "mk": "Инфраструктура"},
	"":                 {"de": "Vorgang", "en": "Item", "ro": "Element", "tr": "Kayıt", "mk": "Ставка"},
}

// TypeLabel: Art des Vorgangs in der Sprache.
func TypeLabel(lang, refType string) string {
	m, ok := typeLabels[refType]
	if !ok {
		m = typeLabels[""]
	}
	return pick(m, lang)
}

// Notice baut den Kurzhinweis. title nur, wenn der Betrieb „Titel in Nachrichten“ eingeschaltet hat (sonst leer).
// Höchstens 300 Zeichen, keine Steuerzeichen.
func Notice(lang, event, refType, link, title string) string {
	tpl, ok := noticeText[event]
	if !ok {
		return ""
	}
	t := TypeLabel(lang, refType)
	if title = clean(title); title != "" {
		t += " „" + truncate(title, 80) + "“"
	}
	s := strings.NewReplacer("{type}", t, "{link}", link).Replace(pick(tpl, lang))
	return truncate(strings.TrimSpace(s), 300)
}

func clean(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s))
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// Antworten des Bots.
var botText = map[string]map[string]string{
	"paired": {
		"de": "Gekoppelt. Du bekommst hier nur Kurzhinweise mit einem Link, nie Inhalte. Welche Hinweise kommen, stellst du im PDH unter „Meine Kanäle“ ein. /stopp löst die Kopplung.",
		"en": "Linked. You only get short notices with a link here, never content. You choose which notices arrive in the PDH under “My channels”. /stopp ends the link.",
		"ro": "Conectat. Primești aici doar notificări scurte cu un link, niciodată conținut. Alegi notificările în PDH, la „Canalele mele”. /stopp încheie conectarea.",
		"tr": "Bağlandı. Burada yalnızca bağlantılı kısa bildirimler alırsınız, içerik asla. Hangi bildirimlerin geleceğini PDH'de „Kanallarım“ bölümünden seçersiniz. /stopp bağlantıyı kaldırır.",
		"mk": "Поврзано. Овде добивате само кратки известувања со врска, никогаш содржина. Известувањата ги избирате во PDH под „Мои канали“. /stopp ја прекинува врската.",
	},
	"badcode": {
		"de": "Code unbekannt oder abgelaufen.",
		"en": "Code unknown or expired.",
		"ro": "Cod necunoscut sau expirat.",
		"tr": "Kod bilinmiyor veya süresi dolmuş.",
		"mk": "Кодот е непознат или истечен.",
	},
	"needpair": {
		"de": "Bitte zuerst im PDH unter „Meine Kanäle“ koppeln.",
		"en": "Please link first in the PDH under “My channels”.",
		"ro": "Conectează mai întâi în PDH, la „Canalele mele”.",
		"tr": "Lütfen önce PDH'de „Kanallarım“ bölümünden bağlayın.",
		"mk": "Прво поврзете во PDH под „Мои канали“.",
	},
	"unlinked": {
		"de": "Die Kopplung ist gelöst. Hinweise kommen nicht mehr hierher.",
		"en": "The link is removed. Notices no longer arrive here.",
		"ro": "Conectarea a fost ștearsă. Notificările nu mai vin aici.",
		"tr": "Bağlantı kaldırıldı. Bildirimler artık buraya gelmez.",
		"mk": "Врската е прекината. Известувањата повеќе не стигнаат тука.",
	},
	"help": {
		"de": "Befehle: /start CODE koppelt, /hilfe zeigt diese Liste, /stopp löst die Kopplung. Melden und Antworten per Chat gibt es noch nicht.",
		"en": "Commands: /start CODE links, /hilfe shows this list, /stopp removes the link. Reporting and replying by chat is not available yet.",
		"ro": "Comenzi: /start COD conectează, /hilfe arată lista, /stopp șterge conectarea. Raportarea și răspunsul prin chat nu există încă.",
		"tr": "Komutlar: /start KOD bağlar, /hilfe bu listeyi gösterir, /stopp bağlantıyı kaldırır. Sohbetle bildirme ve yanıtlama henüz yok.",
		"mk": "Команди: /start КОД поврзува, /hilfe ја прикажува листата, /stopp ја прекинува врската. Пријавување и одговор преку чат сè уште нема.",
	},
	"test": {
		"de": "PDH: Testnachricht. Die Verbindung funktioniert.",
		"en": "PDH: Test message. The connection works.",
		"ro": "PDH: Mesaj de test. Conexiunea funcționează.",
		"tr": "PDH: Test mesajı. Bağlantı çalışıyor.",
		"mk": "PDH: Тест порака. Врската работи.",
	},
	"summary": {
		"de": "PDH: Es gibt weitere neue Hinweise. Bitte im PDH nachsehen.",
		"en": "PDH: There are more new notices. Please check the PDH.",
		"ro": "PDH: Există mai multe notificări noi. Verifică în PDH.",
		"tr": "PDH: Başka yeni bildirimler var. Lütfen PDH'ye bakın.",
		"mk": "PDH: Има повеќе нови известувања. Погледнете во PDH.",
	},
}

// Bot liefert einen Antworttext des Bots.
func Bot(lang, key string) string { return pick(botText[key], lang) }
