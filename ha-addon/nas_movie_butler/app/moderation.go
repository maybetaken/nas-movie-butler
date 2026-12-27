package main

import (
	"regexp"
	"strings"
)

// The app is meant for family use. Search results, follow-list episodes and
// resolved download files that look like adult content or adult ad spam are
// dropped completely instead of being ranked low.
var adultKeywords = []string{
	// Chinese adult / porn markers.
	"成人", "色情", "情色", "黄片", "毛片", "三级片", "三级电影", "里番", "肉番", "禁漫",
	"无码", "有码", "无码流出", "有码流出", "AV女优", "女优", "日本AV", "国产AV", "无码AV",
	"有码AV", "AV在线", "AV视频", "AV下载", "AV电影", "番号",
	// Solicitation and prostitution ads commonly appended to pirate torrents.
	"约炮", "同城约", "约操", "上门服务", "美女上门", "楼凤", "嫖娼", "援交", "包夜",
	"一夜情", "外围女", "嫩模", "站街", "探花视频", "探花直播",
	// Explicit sexual content.
	"少妇", "人妻", "偷情", "乱伦", "强奸", "迷奸", "轮奸", "迷药", "春药", "媚药", "催情",
	"做爱", "性爱", "性交", "自慰", "手淫", "口交", "乳交", "肛交", "足交", "射精", "潮吹",
	"换妻", "群P", "多P", "调教", "性奴", "SM调教", "巨乳", "美乳", "爆乳", "大奶",
	"骚逼", "嫩逼", "小穴", "淫穴", "肉棒", "鸡巴", "阴茎", "阴道", "骚货", "淫荡", "淫妇",
	"淫妻", "淫乱", "母狗", "骚妇", "荡妇", "婊子", "妓女", "嫖客", "裸聊", "裸照", "裸体",
	"全裸", "露点", "不雅视频", "不雅照", "私密视频", "泄密流出", "流出视频", "云盘泄密",
	"国产自拍", "自拍偷拍", "偷拍视频", "酒店偷拍", "福利姬", "成人短爽剧", "成人抖音",
	"成人APP", "成人视频", "成人电影", "成人网站", "成人直播", "成人网", "黄网", "色情网站",
	"色情视频", "色情电影", "色情直播", "干了她", "操了她", "肏", "玩嘿", "幼女", "幼交",
	"兽交", "人兽", "性瘾", "性虐", "性侵", "春宫", "春画", "无毛", "嫩穴", "骚穴",
	"淫水", "爱液", "跳蛋", "按摩棒", "飞机杯", "打飞机", "撸管", "约嫖", "包养",
	"陪睡", "陪浴", "裸陪", "陪侍", "色情片", "黄碟",
}

// Short Chinese adult markers need a non-Latin boundary so titles such as
// "Java片" are not mistaken for "A片".
var adultShortRe = regexp.MustCompile(`(?i)(?:^|[^a-z])(?:a片|h片)`)

// Latin tokens that are unambiguous adult markers. Word boundaries keep normal
// titles such as "Sex Education", "Middlesex", "The Naked Gun" or "Dick Tracy"
// from being matched.
var adultLatinRe = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:porn|porno|pornography|pornstar|pornstars|xxx|nsfw|hentai|jav|onlyfans|onlyfan|fansly|brazzers|bangbros|realitykings|naughtyamerica|myfreecams|chaturbate|stripchat|xvideos|xhamster|pornhub|redtube|youporn|spankbang|milf|gilf|blowjob|blowjobs|handjob|handjobs|footjob|footjobs|titjob|titjobs|rimjob|cumshot|cumshots|creampie|creampies|gangbang|gangbangs|threesome|foursome|orgy|bukkake|deepthroat|dildo|dildos|slut|sluts|slutty|whore|whores|camgirl|camgirls|sexcam|sextape|sextapes|pussy|pussies|3p|4p|lolicon|shotacon)(?:[^a-z0-9]|$)`)

var adultPhraseRe = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:sex[\s._-]*(?:tape|tapes|video|videos|clip|clips|movie|movies|film|films|scene|scenes|party|doll|dolls)|big[\s._-]*tits|big[\s._-]*boobs|big[\s._-]*cock|big[\s._-]*cocks|huge[\s._-]*cock|huge[\s._-]*cocks|hardcore[\s._-]*sex|anal[\s._-]*sex|oral[\s._-]*sex|lesbian[\s._-]*sex|gay[\s._-]*sex|live[\s._-]*sex|adult[\s._-]*(?:video|videos|movie|movies|film|films|content|webcam|toy|toys))(?:[^a-z0-9]|$)`)

// Adult ad domains seen in spam torrent titles and fake file names.
var adultAdRe = regexp.MustCompile(`(?i)(?:228819\.xyz|6c6c\.lol|668800\.xyz|youpian8?\.(?:com|net)|mtcang\.(?:com|net)|mitaocang\.com|bhc886\.com|ddpp\.info)`)

// IsAdultText reports whether any supplied text contains adult content or
// adult ad spam. It is deliberately a substring + word-boundary check because
// it must also catch mixed titles like "成人短爽剧▶手机搜...".
func IsAdultText(parts ...string) bool {
	for _, part := range parts {
		if part == "" {
			continue
		}
		lower := strings.ToLower(part)
		for _, kw := range adultKeywords {
			if strings.Contains(lower, strings.ToLower(kw)) {
				return true
			}
		}
		if adultShortRe.MatchString(lower) || adultLatinRe.MatchString(lower) || adultPhraseRe.MatchString(lower) || adultAdRe.MatchString(lower) {
			return true
		}
	}
	return false
}

// candidateIsAdult checks both the display title and the magnet's display
// name, because some sources keep the original adult file name only in dn.
func candidateIsAdult(c Candidate) bool {
	if IsAdultText(c.Title) {
		return true
	}
	if _, _, dn, _, ok := parseMagnet(c.Magnet); ok && IsAdultText(dn) {
		return true
	}
	return false
}

// blockedContentError is the user-facing error for an adult search or follow
// name. It uses a neutral message that is suitable for a family page.
func blockedContentError() *SelectionError {
	return &SelectionError{
		Code:    "blocked_content",
		Message: "这里只提供适合全家观看的影视内容，不支持搜索或添加这类内容。",
		Status:  400,
	}
}
