import '@mantine/core/styles.layer.css';
import '@mantine/notifications/styles.layer.css';
import '@mantine/carousel/styles.layer.css';
import '@mantine/charts/styles.layer.css';
import 'mantine-datatable/styles.layer.css';
import '@/app/global.css'

import { ColorSchemeScript } from '@mantine/core';
import type { Metadata } from "next";
import Providers from './providers';
import { serializeRuntimeEnv } from '@/app/lib/runtimeEnv';
import { getLocale } from 'next-intl/server';
import { connection } from 'next/server';
import { NextIntlClientProvider } from 'next-intl';
import ForceLogin from './components/authentication/ForceLogin';

export const metadata: Metadata = {
  title: "Ganymede",
  description: "A platform to archive live streams and videos.",
};

export default async function RootLayout({
  children,
}: Readonly<{
  children: React.ReactNode;
}>) {

  // Runtime environment values must be serialized per request, not baked in
  // during a static build.
  await connection()
  const locale = await getLocale()

  return (
    <html lang={locale} suppressHydrationWarning>
      <head>
        <script
          dangerouslySetInnerHTML={{
            __html: `window.__GANYMEDE_ENV__=${serializeRuntimeEnv()}`,
          }}
        />
        <ColorSchemeScript defaultColorScheme='dark' />
      </head>
      <body>

        <NextIntlClientProvider>
          <Providers>
            {/* ForceLogin prevents rendering the rest of the page if login is required */}
            <ForceLogin>{children}</ForceLogin>
          </Providers>
        </NextIntlClientProvider>

      </body>
    </html>
  );
}
