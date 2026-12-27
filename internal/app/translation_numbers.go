package app

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	digits     = regexp.MustCompile(`(?:[0-9]{1,3}(?:,[0-9]{3})+|[0-9]+)(?:\.[0-9]+)?`)
	numberWord = regexp.MustCompile(`\b[A-Za-z]+\b|[零〇一二两三四五六七八九十百千万亿]+`)
	cardinals  = map[string]string{
		"zero": "0", "one": "1", "two": "2", "twice": "2", "three": "3", "four": "4", "five": "5", "six": "6",
		"seven": "7", "eight": "8", "nine": "9", "ten": "10", "eleven": "11", "twelve": "12",
		"零": "0", "〇": "0", "一": "1", "二": "2", "两": "2", "三": "3", "四": "4", "五": "5", "六": "6",
		"七": "7", "八": "8", "九": "9", "十": "10", "十一": "11", "十二": "12",
	}
	unitSuffix = regexp.MustCompile(`^(?:[wkKMGTB]|[ \t]+(?:[wkKMGTB]|[KMGT]i?B)\b|[ \t]*(?i:million|thousand|billion|hundred)\b)`)
)

// Only the source context grants an exemption. A space before a unit
// is optional, but a letter in an ordinary word like "workers" is no unit.
func exemptNumber(before, after string) bool {
	const adjacent = "百千万亿多几来余月日号年点%第"
	before = strings.TrimRight(before, " \t")
	left, n := utf8.DecodeLastRuneInString(before)
	right, _ := utf8.DecodeRuneInString(strings.TrimLeft(after, " \t"))
	if strings.ContainsRune(adjacent, left) || strings.ContainsRune(adjacent, right) || unitSuffix.MatchString(after) {
		return true
	}
	return strings.ContainsRune("wkKMGTB", left) && (len(before) == n || !wordByte(before[len(before)-n-1]))
}

// Strip formatting without rounding long integers or decimals.
func decimalValue(number string) string {
	whole, frac, _ := strings.Cut(strings.ReplaceAll(number, ",", ""), ".")
	whole = strings.TrimLeft(whole, "0")
	if whole == "" {
		whole = "0"
	}
	if frac = strings.TrimRight(frac, "0"); frac != "" {
		return whole + "." + frac
	}
	return whole
}

// Only ordinary digits in the source create obligations. A target
// cardinal may satisfy one occurrence. Extra numbers are harmless here.
func sameNumbers(source, result string) bool {
	needed := map[string]int{}
	for _, m := range digits.FindAllStringIndex(source, -1) {
		if !exemptNumber(source[:m[0]], source[m[1]:]) {
			needed[decimalValue(source[m[0]:m[1]])]++
		}
	}
	if len(needed) == 0 {
		return true
	}
	match := func(value string) {
		if needed[value] > 0 {
			needed[value]--
			if needed[value] == 0 {
				delete(needed, value)
			}
		}
	}
	for _, v := range digits.FindAllString(result, -1) {
		match(decimalValue(v))
	}
	if len(needed) > 0 {
		for _, word := range numberWord.FindAllString(result, -1) {
			match(cardinals[strings.ToLower(word)])
		}
	}
	return len(needed) == 0
}
