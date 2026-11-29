// contentLang marks what people and agents write (messages, replies, the
// composer's draft) as in the reader's own language: the app's own words
// stay English, but conversations are mostly in the reader's.
export const contentLang = typeof navigator === "undefined" ? undefined : navigator.language;
