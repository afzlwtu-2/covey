package com.afzaltahir.covey

import org.junit.Assert.assertEquals
import org.junit.Test

class RomanHindiTest {
    @Test
    fun hindiRecognizerSentencesBecomeRomanUrdu() {
        mapOf(
            "यार यह टेस्ट चला के बताओ क्या हुआ" to "yaar yeh test chala ke batao kya hua",
            "अगर सब पास हो गए तो कमिट कर दो और फोन पे इंस्टॉल कर दो" to
                "agar sab paas ho gaye to commit kar do aur phone pe install kar do",
            "मुझे नहीं पता कि यह क्यों नहीं चल रहा।" to "mujhe nahi pata ke yeh kyun nahi chal raha.",
            "ls कमांड चलाओ" to "ls command chalao",
            "आज ५ फ़ाइलें डाउनलोड करो" to "aaj 5 files download karo",
            // Precomposed nukta letters (U+095B) match the dictionary too.
            "ज़रूर" to "zaroor",
        ).forEach { (hindi, roman) -> assertEquals(hindi, roman, RomanHindi.convert(hindi)) }
    }

    @Test
    fun unknownWordsDropSilentVowels() {
        mapOf(
            "करना" to "karna", "समझना" to "samajhna", "बदलना" to "badalna", "कमरा" to "kamra",
            "देखना" to "dekhna", "खाना" to "khana", "पानी" to "pani", "हमारा" to "hamara",
            "किताब" to "kitaab", "दरवाज़ा" to "darwaza", "रंग" to "rang", "ज़िंदगी" to "zindagi",
            "ख़ुशी" to "khushi", "मोबाइल" to "mobail",
        ).forEach { (hindi, roman) -> assertEquals(hindi, roman, RomanHindi.convert(hindi)) }
        assertEquals("hello world", RomanHindi.convert("hello world"))
        // Nothing in Devanagari ever reaches the screen.
        val sample = "यह \u0951\u0970 नया वाक्य है। ॐ"
        val roman = RomanHindi.convert(sample)
        assert(roman.none { it in '\u0900'..'\u097F' }) { roman }
    }
}
