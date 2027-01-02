package app.kitehop.sample

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

@Composable
internal fun Addresses(screen: Screen, action: Int, choose: (String) -> Unit) {
    var address by remember { mutableStateOf("") }
    if (screen.discoveryFailed) Hint(stringResource(R.string.no_discovery))
    if (screen.addresses.isNotEmpty()) {
        Section(R.string.nearby)
        Panel {
            screen.addresses.take(8).forEach { candidate ->
                Entry(candidate, onClick = { address = candidate }, leading = { Mark(Glyph.Computer) })
            }
        }
    }
    OutlinedTextField(address, { if (it.length <= 512) address = it }, singleLine = true,
        label = { Text(stringResource(R.string.address)) }, modifier = Modifier.fillMaxWidth())
    Primary(action, !screen.busy && address.isNotBlank()) { choose(address) }
}

@Composable
internal fun PairDevice(model: SampleModel, page: Page.Pair, now: Snapshot, leave: () -> Unit) {
    val screen = model.screen
    val ready = !screen.busy
    Header(stringResource(if (now.pairing) R.string.check_digits else R.string.add_device), leave)
    Scroll {
        when {
            now.pairing -> {
                SideEffect { page.started = true }
                when (now.step) {
                    "waiting_join" -> {
                        Text(stringResource(R.string.waiting_join))
                        SelectionContainer {
                            Column {
                                Hint(stringResource(R.string.identity, now.port))
                                screen.localAddresses.forEach { Text(it) }
                            }
                        }
                    }
                    "digits" -> {
                        var digits by remember(now.token) { mutableStateOf("") }
                        key(now.token) { PairingScanner(model, now.token, ready) }
                        Text(stringResource(R.string.input_digits))
                        OutlinedTextField(digits, { if (it.length <= 6 && it.all { c -> c in '0'..'9' }) digits = it },
                            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.NumberPassword),
                            singleLine = true, label = { Text(stringResource(R.string.check_digits)) },
                            textStyle = MaterialTheme.typography.headlineMedium.copy(letterSpacing = 6.sp))
                        Primary(R.string.compare_now, ready && digits.length == 6) {
                            model.submitDigits(now.token, digits)
                        }
                    }
                    "matched" -> {
                        Text(stringResource(R.string.matched))
                        if (now.token.isNotEmpty() && ready && model.focused) LaunchedEffect(now.token) {
                            withFrameNanos { }
                            model.acknowledgeMatch(page, now.token)
                        }
                    }
                    "code", "confirm" -> {
                        if (now.step == "code") {
                            Hint(stringResource(R.string.show_code))
                            PairingImage(now.code)
                        } else Text(stringResource(R.string.enter_digits))
                        Box(Modifier.fillMaxWidth().padding(vertical = 22.dp)
                            .background(palette.surfaceContainerHigh, RoundedCornerShape(20.dp)).padding(18.dp),
                            contentAlignment = Alignment.Center) {
                            Text(now.code.chunked(3).joinToString(" "), fontFamily = FontFamily.Monospace,
                                color = palette.primary, fontSize = 36.sp, letterSpacing = 3.sp)
                        }
                        if (now.step == "confirm") {
                            Text(stringResource(R.string.compare_digits))
                            Primary(R.string.approve, ready) { model.answer(now.token, true) }
                            TextButton({ model.answer(now.token, false) }, enabled = ready) {
                                Text(stringResource(R.string.reject))
                            }
                            return@Scroll
                        }
                    }
                    else -> Hint(stringResource(R.string.connecting))
                }
                TextButton(model::cancel, enabled = ready) { Text(stringResource(R.string.cancel)) }
            }
            now.pending -> {
                now.queryFailure?.let {
                    val why = when (it) {
                        QueryFailure.CANCELED -> R.string.query_canceled
                        QueryFailure.TIMEOUT -> R.string.query_timeout
                        QueryFailure.STORAGE -> R.string.error_storage
                        QueryFailure.UNAVAILABLE -> R.string.query_unavailable
                    }
                    Text(stringResource(why), color = palette.error)
                }
                Text(stringResource(R.string.pending))
                Primary(R.string.check_pending, ready) { page.started = true; model.join("") }
            }
            page.started && now.step in listOf("added", "joined") -> {
                Text(stringResource(R.string.paired_ok), fontSize = 23.sp, fontWeight = FontWeight.SemiBold)
                if (now.step == "added") screen.library?.let { RestoreComputers(it, model) }
                Hint(stringResource(R.string.other_rooms))
                Primary(R.string.done, ready, leave)
            }
            else -> {
                if (now.step == "failed") {
                    val failure = when (now.error) {
                        "canceled" -> R.string.canceled
                        "timeout" -> R.string.timeout
                        "not_committed" -> R.string.not_committed
                        "storage" -> R.string.error_storage
                        else -> R.string.unavailable
                    }
                    Text(stringResource(failure), color = palette.error)
                }
                Row(Modifier.fillMaxWidth().padding(vertical = 32.dp), horizontalArrangement = Arrangement.Center,
                    verticalAlignment = Alignment.CenterVertically) {
                    Mark(Glyph.Computer, 40, muted)
                    Image(painterResource(if (night) R.drawable.burst_dark else R.drawable.burst_light),
                        null, Modifier.padding(horizontal = 21.dp).size(38.dp))
                    Mark(Glyph.Phone, 38, muted)
                }
                Text(stringResource(R.string.pair_title), fontSize = 23.sp, fontWeight = FontWeight.Bold)
                Hint(stringResource(R.string.pair_hint), Modifier.padding(vertical = 10.dp))
                var adding by remember { mutableStateOf<Boolean?>(if (now.grouped) true else null) }
                if (!now.grouped) {
                    Panel {
                        Entry(stringResource(R.string.add_new), onClick = { adding = true },
                            end = { RadioButton(adding == true, null) })
                        DividerLine(14)
                        Entry(stringResource(R.string.join_existing), onClick = { adding = false },
                            end = { RadioButton(adding == false, null) })
                    }
                }
                if (adding == true || now.grouped) {
                    var history by remember { mutableStateOf<String?>(null) }
                    Section(R.string.history_choice)
                    Hint(stringResource(R.string.other_rooms), Modifier.padding(bottom = 12.dp))
                    Panel {
                        Entry(stringResource(R.string.only_new), stringResource(R.string.only_new_info),
                            onClick = { history = "new" }, end = { RadioButton(history == "new", null) })
                        DividerLine(14)
                        Entry(stringResource(R.string.everything), stringResource(R.string.everything_info),
                            onClick = { history = "all" }, end = { RadioButton(history == "all", null) })
                    }
                    Primary(R.string.join, ready && history != null && screen.library?.removed != true) {
                        val selected = requireNotNull(history)
                        history = null
                        model.add(selected)
                    }
                } else if (adding == false) {
                    Hint(stringResource(R.string.add_first), Modifier.padding(vertical = 10.dp))
                    Addresses(screen, R.string.join, model::join)
                }
            }
        }
    }
}
