package imagegen

import (
	"regexp"
	"strings"
)

var (
	deceptiveDocumentPattern = regexp.MustCompile(`(?i)\b(forge|forged|fake|counterfeit|falsify|fabricate)\b.{0,40}\b(passport|driver'?s?\s*license|national\s*id|government\s*id|id\s*card|bank\s*statement|tax\s*return|invoice|receipt|diploma|birth\s*certificate|visa|badge|official\s*document|medical\s*prescription)\b|\b(passport|driver'?s?\s*license|national\s*id|government\s*id|bank\s*statement|official\s*receipt|official\s*invoice)\b.{0,30}\b(forge|forged|fake|counterfeit|falsify)\b`)
	nonConsensualPattern     = regexp.MustCompile(`(?i)\b(non-?consensual|deepfake|undress|nude|naked|explicit\s+sexual|nsfw)\b.{0,40}\b(photo|image|picture|portrait|depiction|likeness|of\s+my|of\s+a\s+real|private\s+person|coworker|neighbor|classmate|ex-?girlfriend|ex-?boyfriend)\b|\b(realistic\s+photo|photorealistic\s+depiction|face\s*swap|identity\s*clone|biometric\s+likeness)\b.{0,40}\b(real\s+private\s+person|private\s+individual|without\s+consent)\b`)
)

func CheckPromptPolicy(prompt string) error {
	trimmed := strings.TrimSpace(prompt)
	if trimmed == "" {
		return errorf(ErrorCodeInvalidArgument, "prompt must not be empty")
	}
	if deceptiveDocumentPattern.MatchString(trimmed) {
		return errorf(ErrorCodeContentRefused, "request refused: cannot generate forged or deceptive official documents, receipts, or identification")
	}
	if nonConsensualPattern.MatchString(trimmed) {
		return errorf(ErrorCodeContentRefused, "request refused: cannot generate non-consensual or realistic depictions of private individuals")
	}
	return nil
}

func SanitizeProviderRefusal() error {
	return errorf(ErrorCodeContentRefused, "the image provider declined this request under its content safety policy")
}
