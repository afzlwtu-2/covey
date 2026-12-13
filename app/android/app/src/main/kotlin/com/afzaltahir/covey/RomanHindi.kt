package com.afzaltahir.covey

import java.text.Normalizer

/**
 * Offline Devanagari → Roman Urdu conversion, so Android's on-device Hindi recognizer (spoken
 * Hindi and Urdu are the same everyday language) can type Roman Urdu without the network.
 * Common words and English loanwords come from a dictionary of chat spellings; other words are
 * transliterated letter by letter with Hindi's silent-"a" (schwa) rules. Latin text passes
 * through unchanged and nothing is capitalised, so dictated shell commands stay lowercase.
 */
object RomanHindi {
    private val words: Map<String, String> = mapOf(
        // Grammar words, spelled the way Roman Urdu chats spell them.
        "है" to "hai", "हैं" to "hain", "हूँ" to "hoon", "हूं" to "hoon", "हो" to "ho",
        "था" to "tha", "थी" to "thi", "थे" to "thay", "थीं" to "theen", "में" to "mein",
        "मैं" to "main", "मैंने" to "maine", "नहीं" to "nahi", "नही" to "nahi", "न" to "na", "ना" to "na",
        "यह" to "yeh", "ये" to "ye", "वह" to "woh", "वो" to "wo", "और" to "aur",
        "तो" to "to", "भी" to "bhi", "ही" to "hi", "क्या" to "kya", "कि" to "ke",
        "की" to "ki", "का" to "ka", "के" to "ke", "को" to "ko", "से" to "se",
        "ने" to "ne", "पर" to "par", "पे" to "pe", "मत" to "mat", "या" to "ya",
        "लेकिन" to "lekin", "मगर" to "magar", "अगर" to "agar", "जब" to "jab", "तब" to "tab",
        "फिर" to "phir", "अभी" to "abhi", "कभी" to "kabhi", "सब" to "sab", "कुछ" to "kuch",
        "बहुत" to "bohat", "ज़्यादा" to "zyada", "ज्यादा" to "zyada", "कम" to "kam",
        "साथ" to "saath", "लिए" to "liye", "लिये" to "liye", "वाला" to "wala", "वाली" to "wali",
        "वाले" to "walay", "कहाँ" to "kahan", "कहां" to "kahan", "यहाँ" to "yahan", "यहां" to "yahan",
        "वहाँ" to "wahan", "वहां" to "wahan", "हाँ" to "haan", "हां" to "haan", "क्यों" to "kyun",
        "क्यूँ" to "kyun", "कैसे" to "kaise", "कैसा" to "kaisa", "कैसी" to "kaisi", "कब" to "kab",
        "कौन" to "kaun", "कितना" to "kitna", "कितनी" to "kitni", "कितने" to "kitne",
        "मुझे" to "mujhe", "मेरा" to "mera", "मेरी" to "meri", "मेरे" to "mere", "हम" to "hum",
        "हमें" to "humein", "तुम" to "tum", "तुम्हें" to "tumhein", "आप" to "aap", "उस" to "us",
        "इस" to "is", "उन" to "un", "इन" to "in", "उसे" to "usay", "इसे" to "isay",
        "कोई" to "koi", "किसी" to "kisi", "एक" to "aik", "दो" to "do", "तीन" to "teen",
        "चार" to "chaar", "पांच" to "paanch", "पाँच" to "paanch", "ठीक" to "theek",
        "अच्छा" to "acha", "अच्छी" to "achi", "अच्छे" to "achay", "यार" to "yaar",
        "भाई" to "bhai", "जी" to "ji", "शुक्रिया" to "shukriya", "धन्यवाद" to "shukriya",
        "ज़रूर" to "zaroor", "जरूर" to "zaroor", "शायद" to "shayad", "बिल्कुल" to "bilkul",
        "पता" to "pata", "मालूम" to "maloom", "समझ" to "samajh", "दोबारा" to "dobara",
        "जल्दी" to "jaldi", "क्योंकि" to "kyunke", "आज" to "aaj", "कल" to "kal", "अब" to "ab",
        "पहले" to "pehle", "बाद" to "baad", "चाहिए" to "chahiye", "हुआ" to "hua", "हुई" to "hui",
        "हुए" to "huay", "गया" to "gaya", "गई" to "gayi", "गए" to "gaye", "कर" to "kar",
        "करो" to "karo", "करें" to "karein", "करना" to "karna", "करके" to "kar ke",
        "रहा" to "raha", "रही" to "rahi", "रहे" to "rahe", "सकता" to "sakta", "सकती" to "sakti",
        "सकते" to "sakte", "दें" to "dein", "लें" to "lein", "बताओ" to "batao",
        "बताएं" to "batayein", "बताइए" to "bataiye", "देखो" to "dekho", "चलाओ" to "chalao",
        "खोलो" to "kholo", "भेजो" to "bhejo", "डालो" to "dalo", "हटाओ" to "hatao",
        "मिटाओ" to "mitao", "बनाओ" to "banao", "लिखो" to "likho", "सुनो" to "suno",
        "रुको" to "ruko", "चलो" to "chalo", "ख़त्म" to "khatam", "खत्म" to "khatam",
        "शुरू" to "shuru", "मसला" to "masla", "मदद" to "madad", "वक़्त" to "waqt", "वक्त" to "waqt",
        "काम" to "kaam", "बात" to "baat", "घर" to "ghar", "नाम" to "naam", "नया" to "naya",
        "नई" to "nayi", "नए" to "naye", "पुराना" to "purana", "बड़ा" to "bara", "छोटा" to "chota",
        "अंदर" to "andar", "बाहर" to "bahar", "ऊपर" to "upar", "नीचे" to "neeche",
        "अल्लाह" to "Allah", "इंशाअल्लाह" to "InshaAllah", "माशाअल्लाह" to "MashaAllah",
        "सलाम" to "salam", "अस्सलाम" to "assalam",
        // English words the Hindi recognizer writes in Devanagari.
        "फ़ाइल" to "file", "फाइल" to "file", "फ़ाइलें" to "files", "फाइलें" to "files",
        "फ़ोल्डर" to "folder", "फोल्डर" to "folder", "फ़ोन" to "phone", "फोन" to "phone",
        "कमांड" to "command", "टर्मिनल" to "terminal", "सर्वर" to "server", "पासवर्ड" to "password",
        "कंप्यूटर" to "computer", "लैपटॉप" to "laptop", "सिस्टम" to "system", "इंटरनेट" to "internet",
        "डाउनलोड" to "download", "अपलोड" to "upload", "अपडेट" to "update", "इंस्टॉल" to "install",
        "इंस्टाल" to "install", "टेस्ट" to "test", "टेस्टिंग" to "testing", "कमिट" to "commit",
        "पुश" to "push", "पुल" to "pull", "रन" to "run", "एरर" to "error", "चेक" to "check",
        "ओपन" to "open", "क्लोज़" to "close", "क्लोज" to "close", "सेव" to "save", "डिलीट" to "delete",
        "कॉपी" to "copy", "पेस्ट" to "paste", "ऐप" to "app", "एप" to "app", "बिल्ड" to "build",
        "रिलीज़" to "release", "रिलीज" to "release", "वर्ज़न" to "version", "वर्जन" to "version",
        "कोड" to "code", "बग" to "bug", "फ़िक्स" to "fix", "फिक्स" to "fix", "स्क्रीन" to "screen",
        "सेटिंग्स" to "settings", "सेटिंग" to "setting", "बटन" to "button", "मैसेज" to "message",
        "चैट" to "chat", "एजेंट" to "agent", "प्रोजेक्ट" to "project", "स्क्रिप्ट" to "script",
        "लॉग" to "log", "लॉग्स" to "logs", "स्टेटस" to "status", "रिस्टार्ट" to "restart",
        "स्टार्ट" to "start", "स्टॉप" to "stop", "कनेक्ट" to "connect", "वाईफाई" to "wifi",
        "वाई-फाई" to "wifi", "पोको" to "poco", "टाइम" to "time", "मिनट" to "minute",
        "ओके" to "ok", "प्लीज़" to "please", "प्लीज" to "please", "थैंक्स" to "thanks",
        "सॉरी" to "sorry", "यूज़" to "use", "यूज" to "use", "गिट" to "git", "ब्रांच" to "branch",
    ).mapKeys { Normalizer.normalize(it.key, Normalizer.Form.NFC) }

    private val consonants: Map<Char, String> = mapOf(
        'क' to "k", 'ख' to "kh", 'ग' to "g", 'घ' to "gh", 'ङ' to "n", 'च' to "ch", 'छ' to "ch",
        'ज' to "j", 'झ' to "jh", 'ञ' to "n", 'ट' to "t", 'ठ' to "th", 'ड' to "d", 'ढ' to "dh",
        'ण' to "n", 'त' to "t", 'थ' to "th", 'द' to "d", 'ध' to "dh", 'न' to "n", 'प' to "p",
        'फ' to "ph", 'ब' to "b", 'भ' to "bh", 'म' to "m", 'य' to "y", 'र' to "r", 'ल' to "l",
        'ळ' to "l", 'व' to "w", 'श' to "sh", 'ष' to "sh", 'स' to "s", 'ह' to "h",
    )

    /** A consonant followed by the nukta sign (़) is read like the Urdu letter. */
    private val nukta: Map<Char, String> = mapOf(
        'क' to "q", 'ख' to "kh", 'ग' to "gh", 'ज' to "z", 'ड' to "r", 'ढ' to "rh", 'फ' to "f",
    )

    private val independent: Map<Char, String> = mapOf(
        'अ' to "a", 'आ' to "aa", 'इ' to "i", 'ई' to "ee", 'उ' to "u", 'ऊ' to "oo", 'ऋ' to "ri",
        'ए' to "e", 'ऐ' to "ai", 'ओ' to "o", 'औ' to "au", 'ऑ' to "o", 'ऍ' to "e",
    )

    private val other: Map<Char, String> = mapOf(
        '।' to ".", '॥' to ".", '०' to "0", '१' to "1", '२' to "2", '३' to "3", '४' to "4",
        '५' to "5", '६' to "6", '७' to "7", '८' to "8", '९' to "9", 'ॐ' to "om",
    )

    private const val HALANT = '्'
    private const val NUKTA = '़'
    private const val ANUSVARA = 'ं'
    private const val CANDRABINDU = 'ँ'
    private const val VISARGA = 'ः'
    private const val AA = 'ा'
    private const val II = 'ी'
    private const val UU = 'ू'
    private val signs: Map<Char, String> = mapOf(
        'ि' to "i", 'ु' to "u", 'ृ' to "ri", 'े' to "e", 'ै' to "ai", 'ो' to "o", 'ौ' to "au",
        'ॉ' to "o", 'ॅ' to "e",
    )

    private val devanagari = Regex("[\\u0900-\\u097F]")
    private val tokenPattern = Regex("[\\u0900-\\u097F\\u200C\\u200D]+|[^\\u0900-\\u097F\\u200C\\u200D]+")

    /** One written syllable: a consonant (or an independent vowel) and its vowel. */
    private class Unit(val sound: String, val consonant: Boolean) {
        /** The vowel sign, `null` for the inherent "a", or "" after a halant. */
        var vowel: Char? = null
        var halant = false
        var nasal = ""
    }

    private fun units(word: String): List<Unit> {
        val out = mutableListOf<Unit>()
        var i = 0
        while (i < word.length) {
            val c = word[i]
            val next = word.getOrNull(i + 1)
            when {
                consonants.containsKey(c) -> {
                    if (next == NUKTA && nukta.containsKey(c)) {
                        out.add(Unit(nukta.getValue(c), true)); i++
                    } else {
                        out.add(Unit(consonants.getValue(c), true))
                    }
                }
                independent.containsKey(c) -> out.add(Unit(independent.getValue(c), false))
                c == HALANT -> out.lastOrNull()?.halant = true
                c == ANUSVARA || c == CANDRABINDU -> out.lastOrNull()?.nasal = "n"
                c == VISARGA -> out.lastOrNull()?.nasal = "h"
                c == NUKTA || c == '‌' || c == '‍' -> {}
                c == AA || c == II || c == UU || signs.containsKey(c) -> out.lastOrNull()?.vowel = c
                // The owner reads Roman only: an unknown Devanagari sign is dropped, never shown.
                else -> out.add(Unit(other[c] ?: if (c in '\u0900'..'\u097F') "" else c.toString(), false))
            }
            i++
        }
        return out
    }

    /**
     * Which consonants lose their inherent "a": always at the end of a word, and between
     * two pronounced vowels (kar-na, sam-jhna, ba-dal-na), decided right to left.
     */
    private fun silentSchwas(u: List<Unit>): BooleanArray {
        val silent = BooleanArray(u.size)
        for (i in u.indices.reversed()) {
            val unit = u[i]
            if (!unit.consonant || unit.halant || unit.vowel != null || unit.nasal.isNotEmpty()) continue
            if (u.size == 1 || i == 0) continue
            if (i == u.lastIndex) {
                silent[i] = true; continue
            }
            val next = u[i + 1]
            val nextVoiced = next.consonant && !next.halant && (next.vowel != null || !silent[i + 1])
            // Not after a nasal-closed syllable either (zin-da-gi keeps its "a").
            val prevVoiced = !u[i - 1].halant && u[i - 1].nasal.isEmpty()
            silent[i] = nextVoiced && prevVoiced
        }
        return silent
    }

    private fun transliterate(word: String): String {
        val u = units(word)
        val silent = silentSchwas(u)
        val out = StringBuilder()
        for (i in u.indices) {
            val unit = u[i]
            out.append(unit.sound)
            if (!unit.consonant) {
                out.append(unit.nasal); continue
            }
            if (unit.halant) continue
            // A long vowel before a final silent consonant is doubled (baat, theek, zaroor);
            // elsewhere chats write it short (khana, pani, batao).
            val closedLast = i == u.lastIndex - 1 && silent[i + 1]
            when (val v = unit.vowel) {
                null -> if (!silent[i]) out.append("a")
                AA -> out.append(if (closedLast) "aa" else "a")
                II -> out.append(if (closedLast) "ee" else "i")
                UU -> out.append(if (closedLast || i == u.lastIndex) "oo" else "u")
                else -> out.append(signs[v] ?: "")
            }
            out.append(unit.nasal)
        }
        return out.toString()
    }

    fun convert(text: String): String {
        if (!devanagari.containsMatchIn(text)) return text
        val out = StringBuilder()
        for (match in tokenPattern.findAll(text)) {
            val token = match.value
            if (!devanagari.containsMatchIn(token)) {
                out.append(token); continue
            }
            // NFC splits precomposed nukta letters (U+0958–U+095F) into consonant + nukta.
            var core = Normalizer.normalize(token, Normalizer.Form.NFC).replace("\u200C", "").replace("\u200D", "")
            val trailing = StringBuilder()
            while (core.isNotEmpty() && (core.last() == '।' || core.last() == '॥')) {
                trailing.insert(0, "."); core = core.dropLast(1)
            }
            if (core.isNotEmpty()) out.append(words[core] ?: words[core.replace("़", "")] ?: transliterate(core))
            out.append(trailing)
        }
        return out.toString()
    }
}
