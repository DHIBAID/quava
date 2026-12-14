package com.dhibaid.quava.service

import android.Manifest
import android.app.Activity
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import android.provider.Settings
import androidx.core.content.ContextCompat
import androidx.core.content.edit
import androidx.core.net.toUri

/**
 * Android 17's local network protection (API 37).
 *
 * An app that targets API 37 needs the runtime permission ACCESS_LOCAL_NETWORK
 * before it can reach devices on the LAN. Without it, advertising over mDNS
 * throws a SecurityException. Quava's whole job is talking to a computer on
 * the same network, so nothing works until the user grants it.
 */
object LocalNetworkAccess {

    /** Null on Android versions that have no such permission. */
    val permission: String? =
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.CINNAMON_BUN) {
            Manifest.permission.ACCESS_LOCAL_NETWORK
        } else {
            null
        }

    fun isGranted(context: Context): Boolean {
        val permission = permission ?: return true
        return ContextCompat.checkSelfPermission(context, permission) == PackageManager.PERMISSION_GRANTED
    }

    /**
     * True once the user has denied the permission in a way that stops Android
     * from showing the prompt again, so the only way left is the app's settings.
     */
    fun isPermanentlyDenied(activity: Activity): Boolean {
        val permission = permission ?: return false
        return !isGranted(activity) &&
                prefs(activity).getBoolean(KEY_ASKED, false) &&
                !activity.shouldShowRequestPermissionRationale(permission)
    }

    /** Call when the system prompt has been shown, so a later denial can be told apart from "never asked". */
    fun markAsked(context: Context) {
        prefs(context).edit { putBoolean(KEY_ASKED, true) }
    }

    fun appSettingsIntent(context: Context): Intent =
        Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, "package:${context.packageName}".toUri())
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)

    private fun prefs(context: Context) =
        context.getSharedPreferences("quava-permissions", Context.MODE_PRIVATE)

    private const val KEY_ASKED = "asked_local_network"
}
