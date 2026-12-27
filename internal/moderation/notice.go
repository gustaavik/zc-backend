package moderation

import (
	"fmt"
	"log/slog"
	"strings"
)

// inform sends the DSA emails: a statement of reasons to the author when content is removed (art. 17),
// and the decision to everyone who reported it (art. 16(5)).
func (s *Service) inform(stype string, removed bool, author *Contact, notices []Notice) {
	if removed && author != nil {
		reasons := make([]string, len(notices))
		for i, n := range notices {
			reasons[i] = n.Reason
		}
		subject, body := s.statement(author.Locale, stype, reasons)
		s.send(*author, subject, body)
	}
	for _, n := range notices {
		subject, body := s.decision(n.Locale, stype, removed)
		s.send(n.Contact, subject, body)
	}
}

func (s *Service) send(c Contact, subject, body string) {
	if err := s.Mail.Send(c.Email, subject, body); err != nil {
		slog.Error("moderation email failed", "err", err)
	}
}

var kinds = map[string][2]string{ // subject type → da, en
	"post": {"et opslag", "a post"}, "comment": {"en kommentar", "a comment"}, "listing": {"en annonce", "a listing"},
	"event": {"en begivenhed", "an event"}, "community": {"et fællesskab", "a community"},
	"message": {"en besked", "a message"}, "user": {"en profil", "a profile"},
}

func kind(locale, stype string) string {
	if locale == "en" {
		return kinds[stype][1]
	}
	return kinds[stype][0]
}

func (s *Service) redress(locale string) string {
	if locale == "en" {
		return fmt.Sprintf("If you disagree, write to %s and someone else will review the decision. "+
			"You can also turn to a certified out-of-court dispute settlement body under the Digital Services Act (Art. 21), or to the courts.", s.Contact)
	}
	return fmt.Sprintf("Er du uenig, så skriv til %s, så ser en anden på afgørelsen. "+
		"Du kan også gå til et certificeret udenretsligt tvistbilæggelsesorgan efter forordningen om digitale tjenester (art. 21) eller til domstolene.", s.Contact)
}

func (s *Service) statement(locale, stype string, reasons []string) (subject, body string) {
	quoted := "- " + strings.Join(reasons, "\n- ")
	if locale == "en" {
		return "Zencial: your content was removed", fmt.Sprintf(
			"We removed %s you shared on Zencial. It was reported, and a moderator found that it breaks our terms or the law.\n\n"+
				"What the report said:\n%s\n\nGround: Zencial's terms, \"Not allowed\" (%s/terms). "+
				"The decision was made by a person, not automatically.\n\n%s\n",
			kind(locale, stype), quoted, s.BaseURL, s.redress(locale))
	}
	return "Zencial: dit indhold er fjernet", fmt.Sprintf(
		"Vi har fjernet %s, du har delt på Zencial. Det blev anmeldt, og en moderator vurderede, at det bryder vores vilkår eller loven.\n\n"+
			"Anmeldelsen lød:\n%s\n\nGrundlag: Zencials vilkår, \"Ikke tilladt\" (%s/terms). "+
			"Afgørelsen er truffet af et menneske, ikke automatisk.\n\n%s\n",
		kind(locale, stype), quoted, s.BaseURL, s.redress(locale))
}

func (s *Service) decision(locale, stype string, removed bool) (subject, body string) {
	if locale == "en" {
		outcome := "We found that it doesn't break our terms or the law, so it stays up."
		if removed {
			outcome = "We found that it breaks our terms or the law and removed it."
			if stype == "user" { // people aren't removed, but warned or suspended
				outcome = "We found that it breaks our terms or the law and have acted on it."
			}
		}
		return "Zencial: about your report", fmt.Sprintf("Thanks for reporting %s on Zencial. A moderator has reviewed it. %s\n\n%s\n",
			kind(locale, stype), outcome, s.redress(locale))
	}
	outcome := "Vi vurderede, at det ikke bryder vores vilkår eller loven, så det bliver liggende."
	if removed {
		outcome = "Vi vurderede, at det bryder vores vilkår eller loven, og har fjernet det."
		if stype == "user" {
			outcome = "Vi vurderede, at det bryder vores vilkår eller loven, og har grebet ind."
		}
	}
	return "Zencial: din anmeldelse", fmt.Sprintf("Tak, fordi du anmeldte %s på Zencial. En moderator har gennemgået det. %s\n\n%s\n",
		kind(locale, stype), outcome, s.redress(locale))
}

var reasons = map[string][2]string{ // reason → da, en
	"name":       {"upassende navn eller brugernavn", "an inappropriate name or username"},
	"harassment": {"chikane, trusler eller hadefuld tale", "harassment, threats or hate speech"},
	"spam":       {"spam, svindel eller falsk profil", "spam, scams or a fake profile"},
	"illegal":    {"ulovligt indhold eller ulovlige varer", "illegal content or goods"},
	"other":      {"andet, der bryder vores vilkår", "something else that breaks our terms"},
}

// sanctioned is the statement of reasons (DSA art. 17) to someone who is warned, renamed or suspended, or whose content is all removed.
func (s *Service) sanctioned(locale string, x Sanction) (subject, body string) {
	en := locale == "en"
	pick := func(da, eng string) string {
		if en {
			return eng
		}
		return da
	}
	var what string
	switch {
	case x.Kind == "warning":
		subject = pick("Zencial: advarsel", "Zencial: a warning")
		what = pick("Du får en advarsel fra Zencial. Sker det igen, kan vi lukke din adgang.",
			"This is a warning from Zencial. If it happens again, we may suspend your account.")
	case x.Kind == "content_removed":
		subject = pick("Zencial: dit indhold er fjernet", "Zencial: your content was removed")
		what = pick("Vi har fjernet dine opslag, kommentarer, annoncer og begivenheder på Zencial. En moderator vurderede, at de bryder vores vilkår eller loven.",
			"We removed your posts, comments, listings and events on Zencial. A moderator found that they break our terms or the law.")
	case x.Kind == "renamed":
		subject = pick("Zencial: dit navn er ændret", "Zencial: your name was changed")
		what = fmt.Sprintf(pick("En moderator har ændret dit navn på Zencial. Du hedder nu %s.",
			"A moderator changed your name on Zencial. It is now %s."), x.NewName)
	case x.Until != nil:
		subject = pick("Zencial: din konto er suspenderet", "Zencial: your account is suspended")
		what = fmt.Sprintf(pick("Du kan ikke logge ind på Zencial før den %s. Derefter virker din konto igen.",
			"You can't log in to Zencial until %s. After that your account works again."), x.Until.Format(pick("02.01.2006", "2 January 2006")))
	default:
		subject = pick("Zencial: din adgang er lukket", "Zencial: your access was revoked")
		what = pick("Du kan ikke længere logge ind på Zencial.", "You can no longer log in to Zencial.")
	}
	if x.Kind == "suspension" && x.Reason == "name" {
		what += pick(" Din profil og dit navn er skjult.", " Your profile and name are hidden.")
	}
	if r, ok := reasons[x.Reason]; ok {
		what += "\n\n" + pick("Begrundelse: "+r[0], "Reason: "+r[1]) + "."
	}
	if x.Note != "" {
		what += "\n\n" + pick("Moderatoren skriver:", "The moderator writes:") + "\n" + x.Note
	}
	return subject, fmt.Sprintf("%s\n\n%s\n\n%s\n", what,
		fmt.Sprintf(pick("Grundlag: Zencials vilkår, \"Ikke tilladt\" (%s/terms). Afgørelsen er truffet af et menneske, ikke automatisk.",
			"Ground: Zencial's terms, \"Not allowed\" (%s/terms). The decision was made by a person, not automatically."), s.BaseURL),
		s.redress(locale))
}
