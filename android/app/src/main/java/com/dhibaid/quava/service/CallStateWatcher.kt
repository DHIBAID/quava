package com.dhibaid.quava.service

import android.content.Context
import android.os.Build
import android.telephony.PhoneStateListener
import android.telephony.TelephonyCallback
import android.telephony.TelephonyManager
import androidx.annotation.RequiresApi
import androidx.core.content.ContextCompat

/**
 * Watches the phone's active-call state and reports whether a call is
 * actually connected - answered or dialing out, not just ringing - so the
 * host can mute its own audio for the duration. Fires immediately on each
 * change instead of going through the slower, diffed DeviceStatus loop,
 * since muting late defeats the point.
 */
class CallStateWatcher(context: Context) {
    private val context = context.applicationContext
    private var onChange: ((Boolean) -> Unit)? = null
    private var telephonyCallback: Any? = null

    // PhoneStateListener is deprecated on API 31+, but the modern
    // TelephonyCallback does not exist below API 31 and the app supports
    // minSdk 24, so the legacy listener is retained for those releases.
    @Suppress("DEPRECATION")
    private var legacyListener: PhoneStateListener? = null

    fun start(changed: (inCall: Boolean) -> Unit) {
        stop()
        onChange = changed
        val telephony = telephony() ?: return

        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            registerCallback(telephony)
        } else {
            registerLegacyListener(telephony)
        }
    }

    fun stop() {
        val telephony = telephony()
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            (telephonyCallback as? TelephonyCallback)?.let { callback ->
                try {
                    telephony?.unregisterTelephonyCallback(callback)
                } catch (_: Exception) {
                }
            }
            telephonyCallback = null
        } else {
            legacyListener?.let { listener ->
                // PhoneStateListener.listen is deprecated on API 31+, but this
                // branch only runs on older releases (see registerLegacyListener).
                @Suppress("DEPRECATION")
                try {
                    telephony?.listen(listener, PhoneStateListener.LISTEN_NONE)
                } catch (_: Exception) {
                }
            }
            legacyListener = null
        }
        onChange = null
    }

    private fun notify(state: Int) {
        onChange?.invoke(state == TelephonyManager.CALL_STATE_OFFHOOK)
    }

    @RequiresApi(Build.VERSION_CODES.S)
    private inner class CallWatcher : TelephonyCallback(), TelephonyCallback.CallStateListener {
        override fun onCallStateChanged(state: Int) = notify(state)
    }

    @RequiresApi(Build.VERSION_CODES.S)
    private fun registerCallback(telephony: TelephonyManager) {
        try {
            CallWatcher().also {
                telephony.registerTelephonyCallback(ContextCompat.getMainExecutor(context), it)
                telephonyCallback = it
            }
        } catch (_: Exception) {
        }
    }

    // PhoneStateListener is deprecated on API 31+, but this legacy path only
    // runs on older releases where the modern TelephonyCallback is unavailable.
    @Suppress("DEPRECATION", "OVERRIDE_DEPRECATION")
    private fun registerLegacyListener(telephony: TelephonyManager) {
        try {
            object : PhoneStateListener() {
                override fun onCallStateChanged(state: Int, phoneNumber: String?) = notify(state)
            }.also {
                telephony.listen(it, PhoneStateListener.LISTEN_CALL_STATE)
                legacyListener = it
            }
        } catch (_: Exception) {
        }
    }

    private fun telephony(): TelephonyManager? =
        context.getSystemService(Context.TELEPHONY_SERVICE) as? TelephonyManager
}
