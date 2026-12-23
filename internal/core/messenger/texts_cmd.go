package messenger

import "strings"

// Antworten des Bots für /melden, /status und Antworten als Kommentar (Telegram M2). Platzhalter in
// geschweiften Klammern setzt Botf ein; eingesetzte Werte sind immer schon bereinigt (CleanInput).
func init() {
	add := func(key string, m map[string]string) { botText[key] = m }

	add("help", map[string]string{
		"de": "Befehle: /melden meldet eine Störung oder ein Ticket, /status zeigt deine offenen Vorgänge, /abbrechen bricht eine Meldung ab, /hilfe zeigt diese Liste, /stopp löst die Kopplung. Antworte auf einen Hinweis, um einen Kommentar zum Vorgang zu schreiben.",
		"en": "Commands: /melden reports a fault or a ticket, /status shows your open items, /abbrechen cancels a report, /hilfe shows this list, /stopp removes the link. Reply to a notice to add a comment to the item.",
		"ro": "Comenzi: /melden raportează o defecțiune sau un tichet, /status arată elementele tale deschise, /abbrechen anulează un raport, /hilfe arată lista, /stopp șterge conectarea. Răspunde la o notificare pentru a adăuga un comentariu.",
		"tr": "Komutlar: /melden arıza veya bilet bildirir, /status açık kayıtlarınızı gösterir, /abbrechen bildirimi iptal eder, /hilfe bu listeyi gösterir, /stopp bağlantıyı kaldırır. Kayda yorum eklemek için bir bildirimi yanıtlayın.",
		"mk": "Команди: /melden пријавува дефект или тикет, /status ги прикажува вашите отворени ставки, /abbrechen ја откажува пријавата, /hilfe ја прикажува листата, /stopp ја прекинува врската. Одговорете на известување за да додадете коментар.",
	})
	add("noreport", map[string]string{
		"de": "Dir fehlt das Recht, per Telegram zu melden. Bitte im PDH melden.",
		"en": "You are not allowed to report by Telegram. Please report in the PDH.",
		"ro": "Nu ai dreptul să raportezi prin Telegram. Raportează în PDH.",
		"tr": "Telegram ile bildirme yetkiniz yok. Lütfen PDH'de bildirin.",
		"mk": "Немате право да пријавувате преку Telegram. Пријавете во PDH.",
	})
	add("askasset", map[string]string{
		"de": "Welche Anlage? Sende den Namen oder einen Teil davon. /abbrechen bricht ab.",
		"en": "Which asset? Send the name or part of it. /abbrechen cancels.",
		"ro": "Ce instalație? Trimite numele sau o parte din el. /abbrechen anulează.",
		"tr": "Hangi tesis? Adını veya bir kısmını gönderin. /abbrechen iptal eder.",
		"mk": "Која инсталација? Испратете го името или дел од него. /abbrechen откажува.",
	})
	add("assetnone", map[string]string{
		"de": "Keine passende Anlage gefunden, die du melden darfst. Versuche einen anderen Namen.",
		"en": "No matching asset found that you may report on. Try another name.",
		"ro": "Nu s-a găsit nicio instalație potrivită pentru care poți raporta. Încearcă alt nume.",
		"tr": "Bildirim yapabileceğiniz uygun tesis bulunamadı. Başka bir ad deneyin.",
		"mk": "Не е пронајдена соодветна инсталација за која смеете да пријавувате. Обидете се со друго име.",
	})
	add("assetpick", map[string]string{
		"de": "Mehrere Anlagen gefunden. Antworte mit der Nummer:\n{list}",
		"en": "Several assets found. Reply with the number:\n{list}",
		"ro": "Au fost găsite mai multe instalații. Răspunde cu numărul:\n{list}",
		"tr": "Birden fazla tesis bulundu. Numarayla yanıtlayın:\n{list}",
		"mk": "Најдени се повеќе инсталации. Одговорете со број:\n{list}",
	})
	add("askkind", map[string]string{
		"de": "Anlage: {asset}. Was meldest du? 1 = Störung, 2 = Ticket.",
		"en": "Asset: {asset}. What do you report? 1 = Fault, 2 = Ticket.",
		"ro": "Instalație: {asset}. Ce raportezi? 1 = Defecțiune, 2 = Tichet.",
		"tr": "Tesis: {asset}. Ne bildiriyorsunuz? 1 = Arıza, 2 = Bilet.",
		"mk": "Инсталација: {asset}. Што пријавувате? 1 = Дефект, 2 = Тикет.",
	})
	add("asktext", map[string]string{
		"de": "Anlage: {asset}. Beschreibe kurz, was los ist (ein bis drei Sätze).",
		"en": "Asset: {asset}. Briefly describe what is wrong (one to three sentences).",
		"ro": "Instalație: {asset}. Descrie pe scurt ce s-a întâmplat (una până la trei propoziții).",
		"tr": "Tesis: {asset}. Ne olduğunu kısaca anlatın (bir ila üç cümle).",
		"mk": "Инсталација: {asset}. Опишете накратко што се случило (една до три реченици).",
	})
	add("textshort", map[string]string{
		"de": "Bitte etwas mehr Text (mindestens 3 Zeichen) oder /abbrechen.",
		"en": "Please send a little more text (at least 3 characters) or /abbrechen.",
		"ro": "Trimite puțin mai mult text (cel puțin 3 caractere) sau /abbrechen.",
		"tr": "Lütfen biraz daha metin gönderin (en az 3 karakter) veya /abbrechen.",
		"mk": "Испратете малку повеќе текст (најмалку 3 знаци) или /abbrechen.",
	})
	add("created", map[string]string{
		"de": "Gemeldet: {nr}. Danke! Du bekommst Hinweise nach deinen Einstellungen. Antworte auf diese Nachricht, um einen Kommentar zu ergänzen.{link}",
		"en": "Reported: {nr}. Thank you! You get notices as set in your settings. Reply to this message to add a comment.{link}",
		"ro": "Raportat: {nr}. Mulțumim! Primești notificări conform setărilor. Răspunde la acest mesaj pentru a adăuga un comentariu.{link}",
		"tr": "Bildirildi: {nr}. Teşekkürler! Bildirimler ayarlarınıza göre gelir. Yorum eklemek için bu mesajı yanıtlayın.{link}",
		"mk": "Пријавено: {nr}. Благодарам! Известувањата стигнуваат според вашите поставки. Одговорете на оваа порака за да додадете коментар.{link}",
	})
	add("createfail", map[string]string{
		"de": "Die Meldung konnte nicht angelegt werden. Bitte später erneut versuchen oder im PDH melden.",
		"en": "The report could not be created. Please try again later or report in the PDH.",
		"ro": "Raportul nu a putut fi creat. Încearcă mai târziu sau raportează în PDH.",
		"tr": "Bildirim oluşturulamadı. Lütfen daha sonra tekrar deneyin veya PDH'de bildirin.",
		"mk": "Пријавата не можеше да се креира. Обидете се подоцна или пријавете во PDH.",
	})
	add("reportrate", map[string]string{
		"de": "Zu viele Meldungen in kurzer Zeit. Bitte später erneut versuchen.",
		"en": "Too many reports in a short time. Please try again later.",
		"ro": "Prea multe rapoarte într-un timp scurt. Încearcă mai târziu.",
		"tr": "Kısa sürede çok fazla bildirim. Lütfen daha sonra tekrar deneyin.",
		"mk": "Премногу пријави за кратко време. Обидете се подоцна.",
	})
	add("cancelled", map[string]string{
		"de": "Abgebrochen.",
		"en": "Cancelled.",
		"ro": "Anulat.",
		"tr": "İptal edildi.",
		"mk": "Откажано.",
	})
	add("nodialog", map[string]string{
		"de": "Es läuft keine Meldung. /melden startet eine, /hilfe zeigt die Befehle.",
		"en": "No report in progress. /melden starts one, /hilfe shows the commands.",
		"ro": "Nu este în curs niciun raport. /melden începe unul, /hilfe arată comenzile.",
		"tr": "Devam eden bildirim yok. /melden başlatır, /hilfe komutları gösterir.",
		"mk": "Нема пријава во тек. /melden започнува една, /hilfe ги прикажува командите.",
	})
	add("media", map[string]string{
		"de": "Hinweis: Fotos und Dateien übernehme ich noch nicht. Bitte im PDH am Vorgang ergänzen.",
		"en": "Note: I do not take photos or files yet. Please add them to the item in the PDH.",
		"ro": "Notă: Încă nu preiau fotografii sau fișiere. Adaugă-le în PDH la element.",
		"tr": "Not: Fotoğraf ve dosyaları henüz almıyorum. Lütfen PDH'de kayda ekleyin.",
		"mk": "Забелешка: Сè уште не примам фотографии и датотеки. Додајте ги во PDH кај ставката.",
	})
	add("statushead", map[string]string{
		"de": "Deine offenen Vorgänge ({n}):",
		"en": "Your open items ({n}):",
		"ro": "Elementele tale deschise ({n}):",
		"tr": "Açık kayıtlarınız ({n}):",
		"mk": "Вашите отворени ставки ({n}):",
	})
	add("statushigh", map[string]string{
		"de": "hoch", "en": "high", "ro": "ridicat", "tr": "yüksek", "mk": "висок",
	})
	add("statusdue", map[string]string{
		"de": "fällig", "en": "due", "ro": "scadent", "tr": "vade", "mk": "рок",
	})
	add("statusnone", map[string]string{
		"de": "Du hast keine offenen Vorgänge.",
		"en": "You have no open items.",
		"ro": "Nu ai elemente deschise.",
		"tr": "Açık kaydınız yok.",
		"mk": "Немате отворени ставки.",
	})
	add("statusmore", map[string]string{
		"de": "… und {n} weitere",
		"en": "… and {n} more",
		"ro": "… și încă {n}",
		"tr": "… ve {n} tane daha",
		"mk": "… и уште {n}",
	})
	add("statusfail", map[string]string{
		"de": "Die Liste ist gerade nicht verfügbar. Bitte später erneut versuchen.",
		"en": "The list is not available right now. Please try again later.",
		"ro": "Lista nu este disponibilă acum. Încearcă mai târziu.",
		"tr": "Liste şu anda kullanılamıyor. Lütfen daha sonra tekrar deneyin.",
		"mk": "Листата моментално не е достапна. Обидете се подоцна.",
	})
	add("commentok", map[string]string{
		"de": "Kommentar zu {nr} gespeichert.",
		"en": "Comment on {nr} saved.",
		"ro": "Comentariul la {nr} a fost salvat.",
		"tr": "{nr} için yorum kaydedildi.",
		"mk": "Коментарот за {nr} е зачуван.",
	})
	add("commentno", map[string]string{
		"de": "Dazu fehlt dir das Recht. Bitte im PDH kommentieren.",
		"en": "You do not have the right to do that. Please comment in the PDH.",
		"ro": "Nu ai dreptul pentru asta. Comentează în PDH.",
		"tr": "Bunun için yetkiniz yok. Lütfen PDH'de yorum yapın.",
		"mk": "Немате право за тоа. Коментирајте во PDH.",
	})
	add("commentfail", map[string]string{
		"de": "Der Kommentar konnte nicht gespeichert werden. Bitte später erneut versuchen.",
		"en": "The comment could not be saved. Please try again later.",
		"ro": "Comentariul nu a putut fi salvat. Încearcă mai târziu.",
		"tr": "Yorum kaydedilemedi. Lütfen daha sonra tekrar deneyin.",
		"mk": "Коментарот не можеше да се зачува. Обидете се подоцна.",
	})
	add("replyunknown", map[string]string{
		"de": "Auf diese Nachricht kann ich nicht als Kommentar antworten. Antworte auf einen Hinweis zu einem Vorgang.",
		"en": "I cannot take a reply to this message as a comment. Reply to a notice about an item.",
		"ro": "Nu pot prelua un răspuns la acest mesaj ca comentariu. Răspunde la o notificare despre un element.",
		"tr": "Bu mesaja verilen yanıtı yorum olarak alamam. Bir kayıtla ilgili bir bildirimi yanıtlayın.",
		"mk": "Не можам да примам одговор на оваа порака како коментар. Одговорете на известување за ставка.",
	})
	add("slow", map[string]string{
		"de": "Zu viele Kommentare in kurzer Zeit. Bitte später erneut versuchen.",
		"en": "Too many comments in a short time. Please try again later.",
		"ro": "Prea multe comentarii într-un timp scurt. Încearcă mai târziu.",
		"tr": "Kısa sürede çok fazla yorum. Lütfen daha sonra tekrar deneyin.",
		"mk": "Премногу коментари за кратко време. Обидете се подоцна.",
	})

	// „über Telegram“ steht vor jedem Kommentar, damit die Herkunft im Vorgang sichtbar ist.
	add("via", map[string]string{
		"de": "(über Telegram)",
		"en": "(via Telegram)",
		"ro": "(prin Telegram)",
		"tr": "(Telegram üzerinden)",
		"mk": "(преку Telegram)",
	})
}

// Botf liefert einen Antworttext des Bots und setzt Platzhalter ein: Botf("de", "created", "{nr}", "ST-0012").
func Botf(lang, key string, kv ...string) string {
	s := Bot(lang, key)
	if len(kv) >= 2 {
		s = strings.NewReplacer(kv...).Replace(s)
	}
	return s
}
