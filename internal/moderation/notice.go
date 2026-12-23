package moderation

import (
	"fmt"
	"log/slog"
	"strings"
)

// inform sends the DSA emails: a statement of reasons to the author when content is removed (art. 17),
// and the decision to everyone who reported it (art. 16(5)).
func (s *Service) inform(stype string, removed bool, author *Contact, notices []Notice) {
	send := func(c Contact, subject, body string) {
		if err := s.Mail.Send(c.Email, subject, body); err != nil {
			slog.Error("moderation email failed", "err", err)
		}
	}
	if removed && author != nil {
		reasons := make([]string, len(notices))
		for i, n := range notices {
			reasons[i] = n.Reason
		}
		subject, body := s.statement(author.Locale, stype, reasons)
		send(*author, subject, body)
	}
	for _, n := range notices {
		subject, body := s.decision(n.Locale, stype, removed)
		send(n.Contact, subject, body)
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
		}
		return "Zencial: about your report", fmt.Sprintf("Thanks for reporting %s on Zencial. A moderator has reviewed it. %s\n\n%s\n",
			kind(locale, stype), outcome, s.redress(locale))
	}
	outcome := "Vi vurderede, at det ikke bryder vores vilkår eller loven, så det bliver liggende."
	if removed {
		outcome = "Vi vurderede, at det bryder vores vilkår eller loven, og har fjernet det."
	}
	return "Zencial: din anmeldelse", fmt.Sprintf("Tak, fordi du anmeldte %s på Zencial. En moderator har gennemgået det. %s\n\n%s\n",
		kind(locale, stype), outcome, s.redress(locale))
}

// closed is the statement of reasons (DSA art. 17) to someone whose access is revoked for their name.
func (s *Service) closed(locale string) (subject, body string) {
	if locale == "en" {
		return "Zencial: your access was revoked", fmt.Sprintf(
			"You can no longer log in to Zencial, and your profile and name are hidden. A moderator found that your name or username breaks our terms.\n\n"+
				"Ground: Zencial's terms, \"Not allowed\" (%s/terms). The decision was made by a person, not automatically.\n\n%s\n",
			s.BaseURL, s.redress(locale))
	}
	return "Zencial: din adgang er lukket", fmt.Sprintf(
		"Du kan ikke længere logge ind på Zencial, og din profil og dit navn er skjult. En moderator vurderede, at dit navn eller brugernavn bryder vores vilkår.\n\n"+
			"Grundlag: Zencials vilkår, \"Ikke tilladt\" (%s/terms). Afgørelsen er truffet af et menneske, ikke automatisk.\n\n%s\n",
		s.BaseURL, s.redress(locale))
}
