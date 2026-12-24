package dev.vandra.android

import android.content.pm.PackageInstaller
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test

class UpdateTest {
    @Test fun onlyTheExpectedSessionCanRequestConfirmationOrFinish() {
        assertNull(installResult(-1, -1, PackageInstaller.STATUS_SUCCESS))
        assertNull(installResult(7, 6, PackageInstaller.STATUS_PENDING_USER_ACTION))
        assertNull(installResult(7, 8, PackageInstaller.STATUS_FAILURE_ABORTED))
        assertEquals("ready", installResult(7, 7, PackageInstaller.STATUS_PENDING_USER_ACTION)?.state)
        assertEquals("current", installResult(7, 7, PackageInstaller.STATUS_SUCCESS)?.state)
        assertEquals("available", installResult(7, 7, PackageInstaller.STATUS_FAILURE_ABORTED)?.state)
    }

    @Test fun installerFailuresUnlockThePageWithAnError() {
        val failures = listOf(
            PackageInstaller.STATUS_FAILURE_STORAGE, PackageInstaller.STATUS_FAILURE_CONFLICT,
            PackageInstaller.STATUS_FAILURE_INCOMPATIBLE, PackageInstaller.STATUS_FAILURE_INVALID,
            PackageInstaller.STATUS_FAILURE_BLOCKED, PackageInstaller.STATUS_FAILURE,
        )
        val messages = failures.map {
            val result = requireNotNull(installResult(2, 2, it))
            assertEquals("error", result.state)
            result.error
        }
        assertFalse(messages.contains(null))
        assertEquals(failures.size, messages.distinct().size)
        assertNotNull(installResult(2, 2, 999)?.error)
    }

    @Test fun aLostConfirmationOrDismissedSessionCannotKeepInstallBusy() {
        assertFalse(resumeSession(exists = true, sameProcess = false, hasPrompt = false))
        assertFalse(resumeSession(exists = false, sameProcess = true, hasPrompt = true))
        assertTrue(resumeSession(exists = true, sameProcess = false, hasPrompt = true))
        assertTrue(resumeSession(exists = true, sameProcess = true, hasPrompt = false))
    }

    @Test fun replacementMustMatchAFreshSingleUseMarker() {
        val values = mutableMapOf("target" to 12L, "time" to 1000L)
        fun take() = takeUpdateMarker(values) { values.clear(); true }
        assertNull(takeUpdateMarker(values) { false })
        val marker = requireNotNull(take())
        assertTrue(marker.matches(12, 121000))
        assertFalse(marker.matches(12, 121001))
        assertFalse(marker.matches(12, 999))
        assertFalse(marker.matches(13, 1000))
        assertNull(take())
    }

    @Test fun onlyTheOfferedBuildWithOurExactSignerSetIsAccepted() {
        fun verify(name: String, code: Long, signers: Set<String>) {
            UpdateDownload.verifyIdentity("example.app", 8, setOf("a"), name, code, signers)
        }
        verify("example.app", 8, setOf("a"))
        assertThrows(IllegalStateException::class.java) { verify("other.app", 8, setOf("a")) }
        assertThrows(IllegalStateException::class.java) { verify("example.app", 7, setOf("a")) }
        assertThrows(IllegalStateException::class.java) { verify("example.app", 8, setOf("a", "b")) }
        assertThrows(IllegalStateException::class.java) {
            UpdateDownload.verifyIdentity("example.app", 8, emptySet(), "example.app", 8, emptySet())
        }
    }

    @Test fun onlyANewerInstalledVersionRequiresRestart() {
        assertFalse(needsRestart(5, 5))
        assertFalse(needsRestart(5, 4))
        assertTrue(needsRestart(5, 6))
    }
}
