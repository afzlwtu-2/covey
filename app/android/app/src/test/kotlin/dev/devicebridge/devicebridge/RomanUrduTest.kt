package dev.devicebridge.devicebridge

import org.junit.Assert.assertEquals
import org.junit.Test

class RomanUrduTest {
    @Test
    fun commonSentencesBecomeNaturalRomanUrdu() {
        mapOf(
            "آپ کیسے ہیں؟" to "aap kaise hain?",
            "میں ٹھیک ہوں، شکریہ۔" to "main theek hoon, shukriya.",
            "فائل کھولو" to "file kholo",
            "ls کمانڈ چلاؤ" to "ls command chalao",
            "السلام علیکم بھائی" to "assalam o alaikum bhai",
            "مجھے نہیں پتا کہ یہ کیوں نہیں چل رہا" to "mujhe nahi pata keh yeh kyun nahi chal raha",
            "آج ۵ فائلیں ڈاؤنلوڈ کرو" to "aaj 5 files download karo",
        ).forEach { (urdu, roman) -> assertEquals(urdu, roman, RomanUrdu.convert(urdu)) }
    }

    @Test
    fun unknownWordsUsePhoneticsAndLatinIsUntouched() {
        assertEquals("hello world", RomanUrdu.convert("hello world"))
        assertEquals("pakstan", RomanUrdu.convert("پاکستان"))
        assertEquals("bacha", RomanUrdu.convert("بچہ"))
        assertEquals("wazir", RomanUrdu.convert("وزیر"))
        assertEquals("katab", RomanUrdu.convert("کتاب"))
    }
}
