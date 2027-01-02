package app.kitehop.sample

import android.Manifest
import android.content.pm.PackageManager
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.Image
import androidx.compose.foundation.layout.*
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import com.journeyapps.barcodescanner.CameraPreview
import com.google.zxing.BarcodeFormat
import com.journeyapps.barcodescanner.BarcodeEncoder
import com.journeyapps.barcodescanner.BarcodeView
import com.journeyapps.barcodescanner.DefaultDecoderFactory

@Composable
internal fun PairingImage(code: String) {
    val image = remember(code) {
        try {
            BarcodeEncoder().encodeBitmap(OpticalCode.payload(code), BarcodeFormat.QR_CODE, 396, 396).asImageBitmap()
        } catch (_: Exception) { null }
    } ?: return
    Box(Modifier.fillMaxWidth(), contentAlignment = Alignment.Center) {
        Image(image, null, Modifier.size(198.dp))
    }
}

@Composable
internal fun PairingScanner(model: SampleModel, token: String, ready: Boolean) {
    val context = LocalContext.current
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    fun valid() = token.isNotBlank() && !model.screen.busy &&
        model.screen.snapshot?.let { it.step == "digits" && it.token == token } == true
    var resumed by remember(lifecycle) { mutableStateOf(lifecycle.currentState.isAtLeast(Lifecycle.State.RESUMED)) }
    var requested by remember { mutableStateOf(false) }
    var scanning by remember { mutableStateOf(false) }
    var denied by remember { mutableStateOf(false) }
    var invalid by remember { mutableStateOf(false) }
    DisposableEffect(lifecycle) {
        val observer = LifecycleEventObserver { _, event ->
            resumed = lifecycle.currentState.isAtLeast(Lifecycle.State.RESUMED)
            if (!resumed) scanning = false
            // A return from the background needs a new tap, even if the
            // permission result arrives later. Never re-open the camera on resume.
            if (event == Lifecycle.Event.ON_STOP) requested = false
        }
        lifecycle.addObserver(observer)
        onDispose { lifecycle.removeObserver(observer) }
    }
    val permission = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) {
        if (!it) denied = true
        scanning = requested && it && valid()
        requested = false
    }
    if (scanning && resumed && model.focused && ready && valid()) {
        val camera = remember { BarcodeView(context) }
        AndroidView(factory = { camera }, modifier = Modifier.fillMaxWidth().height(220.dp))
        DisposableEffect(camera, lifecycle, token) {
            var active = true
            fun releaseCamera() {
                if (active) {
                    active = false
                    scanning = false
                    camera.stopDecoding()
                    camera.pause()
                }
            }
            val observer = LifecycleEventObserver { _, event ->
                if (event == Lifecycle.Event.ON_PAUSE || event == Lifecycle.Event.ON_STOP) releaseCamera()
            }
            lifecycle.addObserver(observer)
            fun unavailable() {
                if (active && scanning) {
                    scanning = false
                    denied = true
                }
            }
            camera.addStateListener(object : CameraPreview.StateListener {
                override fun previewSized() {}
                override fun previewStarted() {}
                override fun previewStopped() {}
                override fun cameraClosed() {}
                override fun cameraError(error: Exception) = unavailable()
            })
            camera.decoderFactory = DefaultDecoderFactory(listOf(BarcodeFormat.QR_CODE))
            camera.decodeContinuous { result ->
                if (active && scanning && resumed && model.focused && valid()) {
                    val digits = OpticalCode.parse(result.text.orEmpty())
                    invalid = digits == null
                    if (digits != null) {
                        releaseCamera()
                        model.submitDigits(token, digits)
                    }
                }
            }
            if (active && valid() && lifecycle.currentState.isAtLeast(Lifecycle.State.RESUMED)) {
                try { camera.resume() } catch (_: RuntimeException) { unavailable() }
            } else releaseCamera()
            onDispose {
                lifecycle.removeObserver(observer)
                releaseCamera()
            }
        }
    }
    OutlinedButton(onClick = {
        denied = false
        invalid = false
        if (scanning) scanning = false
        else if (!context.packageManager.hasSystemFeature(PackageManager.FEATURE_CAMERA_ANY)) denied = true
        else if (context.checkSelfPermission(Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED) scanning = true
        else {
            requested = true
            permission.launch(Manifest.permission.CAMERA)
        }
    }, enabled = scanning || (!requested && resumed && ready && valid())) {
        Text(stringResource(if (scanning) R.string.stop_scanning else R.string.scan_code))
    }
    if (denied || invalid) Hint(stringResource(if (denied) R.string.camera_unavailable else R.string.invalid_qr))
}
