import React from "react";
import {createRoot} from "react-dom/client";
import {App} from "./App";
import "./styles.css";

declare global {
    interface Window {
        Telegram?: { WebApp?: { initData: string; ready?: () => void; expand?: () => void } };
    }
}

window.Telegram?.WebApp?.ready?.();
window.Telegram?.WebApp?.expand?.();

const root = document.getElementById("root");
if (!root) throw new Error("Mini App root is missing");
createRoot(root).render(<React.StrictMode><App initData={window.Telegram?.WebApp?.initData ?? ""}/></React.StrictMode>);
