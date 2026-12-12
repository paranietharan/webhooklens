import type { Metadata } from "next";
import "./globals.css";

export const metadata: Metadata = {
  title: "WebHookLens — Real-Time Webhook Inspector & Gateway",
  description:
    "Capture, verify, inspect, forward, and replay webhooks in real time.",
};

export default function RootLayout({
  children,
}: {
  children: React.ReactNode;
}) {
  return (
    <html lang="en">
      <body className="min-h-screen antialiased">{children}</body>
    </html>
  );
}
