import { useEffect, useState } from "react";

import { useRTCStore } from "@hooks/stores";
import { useJsonRpc } from "@hooks/useJsonRpc";
import { Button } from "@components/Button";
import { Checkbox } from "@components/Checkbox";
import { InputFieldWithLabel } from "@components/InputField";
import { SettingsItem } from "@components/SettingsItem";
import notifications from "@/notifications";
import { m } from "@localizations/messages";

interface AccessPointStatus {
  enabled: boolean;
  ssid: string;
  passwordSet: boolean;
  active: boolean;
  open: boolean;
  address: string;
}

export default function WifiAccessPointCard() {
  const { send } = useJsonRpc();
  const channel = useRTCStore(state => state.rpcDataChannel);
  const [status, setStatus] = useState<AccessPointStatus | null>(null);
  const [password, setPassword] = useState("");
  const [pending, setPending] = useState(false);

  useEffect(() => {
    setPending(false);
    if (channel?.readyState !== "open") return;
    let live = true;
    const refresh = () =>
      send("getQ1AccessPoint", {}, response => {
        if (live && "result" in response) setStatus(response.result as AccessPointStatus);
      });
    refresh();
    const timer = setInterval(refresh, 5000);
    return () => {
      live = false;
      clearInterval(timer);
    };
  }, [channel, send]);

  if (!status) return null;

  const save = (enabled: boolean, newPassword: string) => {
    setPending(true);
    send("setQ1AccessPoint", { enabled, password: newPassword }, response => {
      setPending(false);
      if ("error" in response) {
        notifications.error(String(response.error.data || response.error.message));
        return;
      }
      setStatus(response.result as AccessPointStatus);
      if (newPassword) {
        setPassword("");
        notifications.success(m.wifi_ap_password_saved());
      }
    });
  };

  const valid = /^[\x20-\x7e]{8,63}$/.test(password);
  const savePassword = () => {
    if (valid && !pending) save(true, password);
  };
  const state = !status.enabled
    ? m.wifi_ap_state_off()
    : status.active
      ? m.wifi_ap_state_active({ ssid: status.ssid, address: status.address })
      : status.passwordSet
        ? m.wifi_ap_state_ready({ ssid: status.ssid })
        : m.wifi_ap_state_no_password();

  return (
    <div className="space-y-3" data-testid="wifi-access-point-settings">
      <SettingsItem title={m.wifi_ap_title()} description={m.wifi_ap_description()}>
        <Checkbox
          checked={status.enabled}
          disabled={pending}
          onChange={e => save(e.target.checked, "")}
        />
      </SettingsItem>
      <p role="status" className="text-sm text-slate-600 dark:text-slate-400">
        {state}
      </p>
      {status.enabled && (
        <div className="flex items-end gap-x-2">
          <InputFieldWithLabel
            type="password"
            size="SM"
            autoComplete="new-password"
            label={status.passwordSet ? m.wifi_ap_password_change() : m.wifi_ap_password()}
            value={password}
            onChange={e => setPassword(e.target.value)}
            onKeyDown={e => {
              if (e.key !== "Enter" || e.nativeEvent.isComposing) return;
              e.preventDefault(); // the page's own form would submit
              savePassword();
            }}
            error={password && !valid ? m.wifi_ap_password_invalid() : undefined}
          />
          <Button
            type="button"
            size="SM"
            theme="light"
            disabled={!valid || pending}
            onClick={savePassword}
            text={m.wifi_ap_password_save()}
          />
        </div>
      )}
    </div>
  );
}
