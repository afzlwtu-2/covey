package dev.devicebridge.devicebridge

/**
 * Offline Urdu-script → Roman Urdu conversion for voice typing (in-app and
 * the DeviceBridge Voice keyboard). Urdu script omits most short vowels, so
 * common words come from a dictionary of chat spellings and other words use
 * phonetic rules with one inserted short "a" after a word's first consonant.
 * Latin text passes through unchanged, and nothing is capitalised so dictated
 * shell commands stay lowercase.
 */
object RomanUrdu {
    private val words: Map<String, String> = mapOf(
        "ہے" to "hai", "ہیں" to "hain", "ہوں" to "hoon", "ہو" to "ho",
        "تھا" to "tha", "تھی" to "thi", "تھے" to "thay", "تھیں" to "theen",
        "گا" to "ga", "گی" to "gi", "گے" to "gay", "رہا" to "raha",
        "رہی" to "rahi", "رہے" to "rahay", "کر" to "kar", "کرو" to "karo",
        "کریں" to "karein", "کرنا" to "karna", "کرتا" to "karta", "کرتی" to "karti",
        "کرتے" to "kartay", "کیا" to "kya", "کیے" to "kiye", "کی" to "ki",
        "کے" to "ke", "کا" to "ka", "کو" to "ko", "سے" to "se",
        "میں" to "main", "نے" to "ne", "پر" to "par", "بھی" to "bhi",
        "تو" to "to", "ہی" to "hi", "نہیں" to "nahi", "نہ" to "na",
        "مت" to "mat", "اور" to "aur", "یا" to "ya", "لیکن" to "lekin",
        "مگر" to "magar", "کہ" to "keh", "اگر" to "agar", "جب" to "jab",
        "تب" to "tab", "پھر" to "phir", "ابھی" to "abhi", "کبھی" to "kabhi",
        "سب" to "sab", "کچھ" to "kuch", "بہت" to "bohat", "زیادہ" to "zyada",
        "کم" to "kam", "ساتھ" to "saath", "لیے" to "liye", "لئے" to "liye",
        "والا" to "wala", "والی" to "wali", "والے" to "walay", "جا" to "ja",
        "جاؤ" to "jao", "جاتا" to "jata", "جاتی" to "jati", "جائے" to "jaye",
        "جائیں" to "jayein", "آ" to "aa", "آؤ" to "aao", "آیا" to "aaya",
        "آئی" to "aayi", "آئے" to "aaye", "دو" to "do", "دیں" to "dein",
        "دیا" to "diya", "دی" to "di", "دے" to "de", "لو" to "lo",
        "لیں" to "lein", "لیا" to "liya", "لے" to "le", "دیکھو" to "dekho",
        "دیکھیں" to "dekhein", "بتاؤ" to "batao", "بتائیں" to "batayein", "کھولو" to "kholo",
        "کھولیں" to "kholein", "بند" to "band", "چلاؤ" to "chalao", "چلائیں" to "chalayein",
        "چل" to "chal", "چلو" to "chalo", "رکو" to "ruko", "سکتا" to "sakta",
        "سکتی" to "sakti", "سکتے" to "saktay", "چاہیے" to "chahiye", "چاہتا" to "chahta",
        "چاہتی" to "chahti", "ہوا" to "hua", "ہوئی" to "hui", "ہوئے" to "huay",
        "ہوگا" to "hoga", "ہوگی" to "hogi", "گیا" to "gaya", "گئی" to "gayi",
        "گئے" to "gaye", "بنا" to "bana", "بناؤ" to "banao", "لکھو" to "likho",
        "لکھیں" to "likhein", "پڑھو" to "parho", "سنو" to "suno", "بولو" to "bolo",
        "بولیں" to "bolein", "مٹاؤ" to "mitao", "ڈالو" to "dalo", "نکالو" to "nikalo",
        "بھیجو" to "bhejo", "بھیجیں" to "bhejein", "ملا" to "mila", "ملی" to "mili",
        "ملے" to "milay", "میں نے" to "main ne", "مجھے" to "mujhe", "میرا" to "mera",
        "میری" to "meri", "میرے" to "mere", "ہم" to "hum", "ہمیں" to "humein",
        "ہمارا" to "hamara", "ہماری" to "hamari", "ہمارے" to "hamare", "تم" to "tum",
        "تمہیں" to "tumhein", "تمہارا" to "tumhara", "تمہاری" to "tumhari", "تمہارے" to "tumhare",
        "آپ" to "aap", "آپکا" to "aapka", "یہ" to "yeh", "وہ" to "woh",
        "اس" to "is", "اسے" to "isay", "ان" to "in", "انہیں" to "inhein",
        "انہوں" to "unhon", "اُس" to "us", "اُن" to "un", "کون" to "kaun",
        "کس" to "kis", "کسی" to "kisi", "کوئی" to "koi", "بھائی" to "bhai",
        "بہن" to "behan", "دوست" to "dost", "جی" to "ji", "جناب" to "janab",
        "کیسے" to "kaise", "کیسا" to "kaisa", "کیسی" to "kaisi", "کہاں" to "kahan",
        "کب" to "kab", "کیوں" to "kyun", "کتنا" to "kitna", "کتنی" to "kitni",
        "کتنے" to "kitnay", "کدھر" to "kidhar", "آج" to "aaj", "کل" to "kal",
        "پرسوں" to "parson", "اب" to "ab", "وقت" to "waqt", "دن" to "din",
        "رات" to "raat", "صبح" to "subah", "شام" to "shaam", "گھنٹے" to "ghantay",
        "منٹ" to "minute", "ٹھیک" to "theek", "اچھا" to "acha", "اچھی" to "achi",
        "اچھے" to "achay", "برا" to "bura", "ہاں" to "haan", "شکریہ" to "shukriya",
        "سلام" to "salam", "السلام علیکم" to "assalam o alaikum", "خدا" to "khuda", "حافظ" to "hafiz",
        "اللہ" to "Allah", "انشاءاللہ" to "InshaAllah", "ماشاءاللہ" to "MashaAllah", "پیار" to "pyar",
        "دل" to "dil", "بات" to "baat", "باتیں" to "baatein", "کام" to "kaam",
        "گھر" to "ghar", "پانی" to "paani", "کھانا" to "khana", "پیسے" to "paise",
        "نام" to "naam", "فائل" to "file", "فائلیں" to "files", "فولڈر" to "folder",
        "فون" to "phone", "کمپیوٹر" to "computer", "سسٹم" to "system", "انٹرنیٹ" to "internet",
        "ڈاؤنلوڈ" to "download", "اپلوڈ" to "upload", "کمانڈ" to "command", "ٹرمینل" to "terminal",
        "سرور" to "server", "پاسورڈ" to "password", "نیا" to "naya", "نئی" to "nayi",
        "نئے" to "naye", "پرانا" to "purana", "بڑا" to "bara", "بڑی" to "bari",
        "چھوٹا" to "chota", "چھوٹی" to "choti", "سارا" to "sara", "ساری" to "sari",
        "سارے" to "saray", "پہلے" to "pehle", "بعد" to "baad", "اندر" to "andar",
        "باہر" to "bahar", "اوپر" to "upar", "نیچے" to "neechay", "یہاں" to "yahan",
        "وہاں" to "wahan", "ایک" to "aik", "تین" to "teen", "چار" to "chaar",
        "پانچ" to "paanch", "چھ" to "chay", "سات" to "saat", "آٹھ" to "aath",
        "نو" to "nau", "دس" to "das", "سو" to "sau", "ہزار" to "hazar",
        "شروع" to "shuru", "ختم" to "khatam", "مسئلہ" to "masla", "مدد" to "madad",
        "ضرور" to "zaroor", "شاید" to "shayad", "بالکل" to "bilkul", "واقعی" to "waqai",
        "پتا" to "pata", "معلوم" to "maloom", "سمجھ" to "samajh", "خیال" to "khayal",
        "یار" to "yaar", "چیز" to "cheez", "چیزیں" to "cheezein", "طرح" to "tarah",
        "جگہ" to "jagah", "دفعہ" to "dafa", "بار" to "baar", "دوبارہ" to "dobara",
        "جلدی" to "jaldi", "آہستہ" to "aahista", "ٹائم" to "time", "کیونکہ" to "kyunke",
    )
    private val letters: Map<String, String> = mapOf(
        "ب" to "b", "پ" to "p", "ت" to "t", "ٹ" to "t", "ث" to "s", "ج" to "j",
        "چ" to "ch", "ح" to "h", "خ" to "kh", "د" to "d", "ڈ" to "d", "ذ" to "z",
        "ر" to "r", "ڑ" to "r", "ز" to "z", "ژ" to "zh", "س" to "s", "ش" to "sh",
        "ص" to "s", "ض" to "z", "ط" to "t", "ظ" to "z", "غ" to "gh", "ف" to "f",
        "ق" to "q", "ک" to "k", "ك" to "k", "گ" to "g", "ل" to "l", "م" to "m",
        "ن" to "n", "ں" to "n", "ھ" to "h", "ہ" to "h", "ة" to "h", "ء" to "",
        "ئ" to "i", "ع" to "",
    )
    private val punctuation: Map<String, String> = mapOf(
        "۔" to ".", "،" to ",", "؟" to "?", "؛" to ";", "٪" to "%", "۰" to "0",
        "۱" to "1", "۲" to "2", "۳" to "3", "۴" to "4", "۵" to "5", "۶" to "6",
        "۷" to "7", "۸" to "8", "۹" to "9",
    )

    private val urduLetter = Regex("[\\u0600-\\u06FF]")
    private val harakat = Regex("[\\u064B-\\u065F\\u0670]")
    private val tokenPattern = Regex("[\\u0600-\\u06FF\\u200C]+|[^\\u0600-\\u06FF\\u200C]+")

    private fun isConsonant(ch: String) = letters.containsKey(ch) && ch != "ء" && ch != "ع" && ch != "ئ"

    private fun phonetic(word: String): String {
        val chars = word.replace(harakat, "").codePoints().toArray().map { String(Character.toChars(it)) }
        val out = StringBuilder()
        for (i in chars.indices) {
            val ch = chars[i]
            val first = i == 0
            val last = i == chars.lastIndex
            val prev = if (i > 0) chars[i - 1] else ""
            val next = if (last) "" else chars[i + 1]
            when (ch) {
                "آ" -> out.append("aa")
                "ا" -> out.append("a")
                "و" -> {
                    out.append(if (first || next == "ا") "w" else "o")
                    if (first && isConsonant(next) && next != "ھ") out.append("a")
                }
                "ی" -> out.append(if (first || next == "ا" || next == "و") "y" else "i")
                "ے" -> out.append(if (last) "ay" else "e")
                "ہ" -> out.append(if (last && isConsonant(prev)) "a" else "h")
                "ع" -> if (first) out.append("a")
                else -> {
                    out.append(letters[ch] ?: punctuation[ch] ?: ch)
                    if (first && isConsonant(ch) && ch != "ھ" && !last && isConsonant(next) && next != "ھ" && next != "ں") {
                        out.append("a")
                    }
                }
            }
        }
        return out.toString()
    }

    fun convert(text: String): String {
        if (!urduLetter.containsMatchIn(text)) return text
        val tokens = tokenPattern.findAll(text).map { it.value }.toList()
        val out = StringBuilder()
        var i = 0
        while (i < tokens.size) {
            val token = tokens[i]
            if (!urduLetter.containsMatchIn(token)) {
                out.append(token); i++; continue
            }
            if (i + 2 < tokens.size && tokens[i + 1] == " ") {
                val phrase = words["$token ${tokens[i + 2]}"]
                if (phrase != null) {
                    out.append(phrase); i += 3; continue
                }
            }
            var core = token.replace(harakat, "").replace("\u200C", "")
            val trailing = StringBuilder()
            while (core.isNotEmpty() && punctuation.containsKey(core.last().toString())) {
                trailing.insert(0, punctuation.getValue(core.last().toString()))
                core = core.dropLast(1)
            }
            if (core.isNotEmpty()) out.append(words[core] ?: phonetic(core))
            out.append(trailing)
            i++
        }
        return out.toString()
    }
}
