// Unit tests for the answer buttons an agent alert gets.
package com.afzaltahir.covey

import org.junit.Assert.assertEquals
import org.junit.Test

class AgentAlertsTest {
    @Test
    fun threeChoicesFillTheButtons() {
        val got = answerActions(listOf("1" to "Yes", "2" to "Yes, and don't ask again for rm commands", "3" to "No", "4" to "Later"))
        assertEquals(listOf("1", "2", "3"), got.map { it.option })
        assertEquals("2. Yes, and don't ask again…", got[1].label)
    }

    @Test
    fun fewerChoicesLeaveRoomForAReply() {
        assertEquals(listOf(AnswerAction("1", "1. Yes"), AnswerAction("2", "2. No"), AnswerAction("", "Reply")),
            answerActions(listOf("1" to "Yes", "2" to "No")))
        assertEquals(listOf(AnswerAction("", "Reply")), answerActions(emptyList()))
    }

    @Test
    fun aFinishedChatOffersToContinue() {
        assertEquals(listOf(AnswerAction("", "Continue")), answerActions(emptyList(), "Continue"))
    }
}
