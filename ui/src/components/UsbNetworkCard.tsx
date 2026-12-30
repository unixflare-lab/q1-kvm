import { useEffect, useState } from "react";

import { useRTCStore } from "@hooks/stores";
import { useJsonRpc } from "@hooks/useJsonRpc";
import { Checkbox } from "@components/Checkbox";
import { ConfirmDialog } from "@components/ConfirmDialog";
import { SelectMenuBasic } from "@components/SelectMenuBasic";
import { SettingsItem } from "@components/SettingsItem";
import notifications from "@/notifications";
import { m } from "@localizations/messages";

interface UsbNetworkStatus {
  enabled: boolean;
  adapter: string;
  active: boolean;
  connected: boolean;
  ethernet: boolean;
  serialConsole: boolean;
}

export default function UsbNetworkCard() {
  const { send } = useJsonRpc();
  const channel = useRTCStore(state => state.rpcDataChannel);
  const [status, setStatus] = useState<UsbNetworkStatus | null>(null);
  // The adapter for the next time the setting is switched on.
  const [chosen, setChosen] = useState<string | null>(null);
  const [change, setChange] = useState<{ enabled: boolean; adapter: string } | null>(null);
  const [pending, setPending] = useState(false);

  useEffect(() => {
    setPending(false);
    if (channel?.readyState !== "open") return;
    let live = true;
    const refresh = () =>
      send("getQ1UsbNetwork", {}, response => {
        if (live && "result" in response) setStatus(response.result as UsbNetworkStatus);
      });
    refresh();
    const timer = setInterval(refresh, 5000);
    return () => {
      live = false;
      clearInterval(timer);
    };
  }, [channel, send]);

  if (!status) return null;

  const adapter = status.enabled ? status.adapter : (chosen ?? status.adapter);
  const blocked = status.serialConsole && !status.enabled;

  const save = () => {
    if (!change) return;
    setPending(true);
    // The device restarts and says so with its own event.
    send("setQ1UsbNetwork", change, response => {
      setPending(false);
      setChange(null);
      if ("error" in response) {
        notifications.error(String(response.error.data || response.error.message));
        return;
      }
      setStatus({ ...status, ...change });
    });
  };

  let state = m.usb_network_state_connected();
  if (blocked) state = m.usb_network_serial_console();
  else if (!status.enabled) state = m.usb_network_state_off();
  else if (!status.active) state = m.usb_network_state_failed();
  else if (!status.ethernet) state = m.usb_network_state_no_ethernet();
  else if (!status.connected) state = m.usb_network_state_waiting();

  return (
    <div className="space-y-3" data-testid="usb-network-settings">
      <SettingsItem title={m.usb_network_title()} description={m.usb_network_description()}>
        <Checkbox
          checked={status.enabled}
          disabled={pending || blocked}
          onChange={e => setChange({ enabled: e.target.checked, adapter })}
        />
      </SettingsItem>
      <p role="status" className="text-sm text-slate-600 dark:text-slate-400">
        {state}
      </p>
      <SelectMenuBasic
        size="SM"
        label={m.usb_network_adapter()}
        value={adapter}
        disabled={pending || blocked}
        options={[
          { value: "rndis", label: m.usb_network_adapter_rndis() },
          { value: "ecm", label: m.usb_network_adapter_ecm() },
        ]}
        onChange={e => {
          if (status.enabled) setChange({ enabled: true, adapter: e.target.value });
          else setChosen(e.target.value);
        }}
      />
      <ConfirmDialog
        open={change !== null}
        onClose={() => setChange(null)}
        title={m.usb_network_confirm_title()}
        description={m.usb_network_confirm_description()}
        confirmText={m.usb_network_confirm_button()}
        variant="warning"
        onConfirm={save}
        isConfirming={pending}
      />
    </div>
  );
}
