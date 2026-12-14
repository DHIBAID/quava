package com.dhibaid.quava.transport

import android.content.Context
import android.net.nsd.NsdManager
import android.net.nsd.NsdServiceInfo
import android.net.wifi.WifiManager
import android.util.Log

class MdnsAdvertiser(private val context: Context) {
    private val nsd = context.getSystemService(Context.NSD_SERVICE) as NsdManager
    private val wifi = context.applicationContext.getSystemService(Context.WIFI_SERVICE) as WifiManager
    private var multicastLock: WifiManager.MulticastLock? = null
    private var listener: NsdManager.RegistrationListener? = null

    /**
     * Starts advertising. Returns false when Android refuses, which on
     * Android 17+ means local network access has not been granted; the
     * caller can try again once it is.
     */
    fun start(port: Int, peerDeviceId: String): Boolean {
        if (listener != null) return true

        multicastLock = wifi.createMulticastLock("quava-mdns").apply {
            setReferenceCounted(false)
            acquire()
        }

        val info = NsdServiceInfo().apply {
            // Build.MODEL is the user-visible system device name (for example RMX2353).
            serviceName = android.os.Build.MODEL
            serviceType = "_quava._udp."
            setPort(port)
            setAttribute("peer_device_id", peerDeviceId)
        }

        val registration = object : NsdManager.RegistrationListener {
            override fun onServiceRegistered(i: NsdServiceInfo) {
                Log.d(TAG, "mdns registered as ${i.serviceName}")
            }

            override fun onRegistrationFailed(i: NsdServiceInfo, code: Int) {
                Log.e(TAG, "mdns registration failed: $code")
            }

            override fun onServiceUnregistered(i: NsdServiceInfo) {
                Log.d(TAG, "mdns unregistered")
            }

            override fun onUnregistrationFailed(i: NsdServiceInfo, code: Int) {
                Log.e(TAG, "mdns unregistration failed: $code")
            }
        }

        return try {
            nsd.registerService(info, NsdManager.PROTOCOL_DNS_SD, registration)
            listener = registration
            true
        } catch (e: SecurityException) {
            Log.w(TAG, "mdns registration refused: ${e.message}")
            multicastLock?.takeIf { it.isHeld }?.release()
            multicastLock = null
            false
        }
    }

    fun stop() {
        listener?.let {
            try {
                nsd.unregisterService(it)
            } catch (_: IllegalArgumentException) {
            }
        }
        listener = null
        multicastLock?.takeIf { it.isHeld }?.release()
        multicastLock = null
    }

    companion object {
        private const val TAG = "Quava"
    }
}
