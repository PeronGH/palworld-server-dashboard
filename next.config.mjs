import os from 'node:os'
import { PHASE_DEVELOPMENT_SERVER } from 'next/constants.js'

function getAllowedDevOrigins() {
  const allowedOrigins = new Set(['localhost', '127.0.0.1'])

  for (const addresses of Object.values(os.networkInterfaces())) {
    for (const address of addresses ?? []) {
      if (address.family === 'IPv4' && !address.internal) {
        allowedOrigins.add(address.address)
      }
    }
  }

  return Array.from(allowedOrigins)
}

export default function createNextConfig(phase) {
  const isDev = phase === PHASE_DEVELOPMENT_SERVER
  const apiProxyTarget = (process.env.API_PROXY_TARGET ?? 'http://127.0.0.1:3001').replace(/\/+$/, '')

  /** @type {import('next').NextConfig} */
  const nextConfig = {
    reactStrictMode: true,
    poweredByHeader: false,
    images: {
      unoptimized: true,
    },
    ...(isDev
      ? {
          allowedDevOrigins: getAllowedDevOrigins(),
          async rewrites() {
            return [
              {
                source: '/api/:path*',
                destination: `${apiProxyTarget}/api/:path*`,
              },
            ]
          },
        }
      : {
          output: 'export',
        }),
  }

  return nextConfig
}
