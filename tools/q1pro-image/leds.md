# Q1 LEDs

The stock DT describes only the two Ethernet LEDs, through `gpio-leds`. The case LED has no LED class device, so `status-led.sh` drives its three active-low GPIOs through sysfs. The color mapping comes from the stock `libgpio.so`.

| LED | Class name | GPIO |
| --- | --- | --- |
| Ethernet link | `eth:link` | GPIO1_A3 |
| Ethernet RX/TX | `eth:act` | GPIO1_A4 |
| Case red | none, sysfs GPIO 66 | GPIO2_A2 |
| Case green | none, sysfs GPIO 67 | GPIO2_A3 |
| Case blue | none, sysfs GPIO 68 | GPIO2_A4 |

| Case light | Meaning |
| --- | --- |
| Solid red | Initial startup |
| Red, 300 ms on / 300 ms off | No link. Wi-Fi is idle. |
| Blue, 150 ms on / 350 ms off | Wi-Fi scan, association or key exchange |
| Solid yellow | A link is up and the device is waiting for an address |
| Blue, 150 ms on / 150 ms off | Bluetooth Wi-Fi setup is open. Select the device in the phone client |
| Cyan, 150 ms on / 150 ms off | Bluetooth pairing awaits confirmation on the phone or computer |
| Solid blue during Bluetooth setup | The current phone can send a Wi-Fi profile |
| Cyan, 1 s on / 1 s off | The Q1's own Wi-Fi network is on, because no other network works |
| Solid green | Ethernet link and a usable address |
| Solid blue outside Bluetooth setup | Wi-Fi is ready |
| Green or blue, 1200 ms on / 150 ms off | An active WebRTC control session over the preferred network |

During a settings-preserving update the update helper controls the case light:

| Case light | Meaning |
| --- | --- |
| Green and blue in turn, 500 ms each | The software volume is being written. Keep the power on |
| Red, 500 ms on / 500 ms off | The update failed. If it keeps blinking, the previous software could not be restored either. Recover through the bootloader |

The LED stays dark during an update when the LEDs are switched off in the settings. The bootloader's recovery page does not use this light.

The status process prefers Ethernet when both interfaces have addresses. It treats tentative or failed IPv6 addresses as unusable. Local KVM requires a reachable IP address. The LED does not measure Internet connectivity.

Run `tools/q1pro-image/test-led.sh` to exercise carrier changes, Bluetooth setup states and the Ethernet activity triggers in a separate network namespace.
