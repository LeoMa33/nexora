const PATHS = {
  infra: 'M6.5 9a2 2 0 1 0-4 0 2 2 0 0 0 4 0M6.5 9H9M12 3.800H9v10.400h3M12 2.300h3.500v3H12zM12 12.700h3.500v3H12z',
  logs: 'M3 4h12M3 7.400h8M3 10.800h10M3 14.200h5',
  services: 'M9 2l6 3.400v7.200L9 16l-6-3.400V5.400zM3.200 5.500L9 8.800l5.800-3.300M9 8.800V16',
  stacks:
    'M9 2.500l6.500 3.300L9 9.100 2.500 5.800zM2.500 9.200L9 12.500l6.500-3.300M2.500 12.400L9 15.700l6.500-3.300',
  networks:
    'M6.500 4.500a2 2 0 1 0-4 0 2 2 0 0 0 4 0M15.500 4.500a2 2 0 1 0-4 0 2 2 0 0 0 4 0M11 13.500a2 2 0 1 0-4 0 2 2 0 0 0 4 0M6.500 4.500h5M5.500 6.200l2.500 5.600M12.500 6.200L10 11.800',
  domains:
    'M15.500 9a6.500 6.500 0 1 0-13 0 6.500 6.500 0 0 0 13 0M2.500 9h13M9 2.500c4 4 4 9 0 13M9 2.500c-4 4-4 9 0 13',
  access:
    'M9 2l6 2.300v4.200c0 3.600-2.500 6.200-6 7.500-3.500-1.300-6-3.900-6-7.500V4.300zM6.500 9l1.800 1.800 3.200-3.400',
  storage:
    'M15 4.500c0 1.200-2.700 2.200-6 2.200S3 5.700 3 4.500s2.700-2.200 6-2.200 6 1 6 2.200zM3 4.500v9c0 1.200 2.700 2.200 6 2.200s6-1 6-2.200v-9M3 9c0 1.200 2.700 2.200 6 2.200s6-1 6-2.200',
  secrets: 'M10 6.500a3.500 3.500 0 1 0-7 0 3.500 3.500 0 0 0 7 0M9 9l6.500 6.500M12.500 12.500l2-2',
  orchestrators:
    'M9 6.500a2.500 2.500 0 1 0 0 5 2.500 2.500 0 0 0 0-5M9 2v2.200M9 13.800V16M2.900 5.500l1.900 1.100M13.200 11.400l1.900 1.100M2.900 12.500l1.900-1.100M13.200 6.600l1.900-1.100',
  servers: 'M3 3h12v5H3zM3 10h12v5H3zM5.500 5.500h.01M5.500 12.500h.01M8 5.500h4.500M8 12.500h4.500',
  registries: 'M3 6l6-3.500L15 6v6l-6 3.500L3 12zM3 6l6 3.500L15 6M9 9.500v6M6 4.300l6 3.500v2.500',
  alerts:
    'M4.500 12.500h9c-1-1-1.300-2-1.300-4.800a3.200 3.200 0 0 0-6.400 0c0 2.800-.3 3.800-1.300 4.800zM7.500 15a1.600 1.600 0 0 0 3 0',
  account: 'M12 5.500a3 3 0 1 0-6 0 3 3 0 0 0 6 0M3 15.500c0-3.300 2.700-5 6-5s6 1.700 6 5',
  close: 'M4.500 4.500l9 9M13.500 4.500l-9 9',
  chevron: 'M5 7l4 4 4-4',
} as const

export type IconName = keyof typeof PATHS

export function Icon({ name, size = 18 }: { name: IconName; size?: number }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 18 18"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.6"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d={PATHS[name]} />
    </svg>
  )
}

export function Logo() {
  return (
    <svg
      width="34"
      height="30"
      viewBox="0 0 34 30"
      fill="none"
      strokeWidth="4"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M5 25V6l5-1 14 20 5-1V5" stroke="#ECEEF2" />
      {(
        [
          ['5', '25', '#F2668B'],
          ['17', '15', '#F5BE3D'],
          ['29', '5', '#5CC3F2'],
        ] as const
      ).map(([x, y, c]) => (
        <circle key={c} cx={x} cy={y} r="3.6" fill="#0A0B0D" stroke={c} strokeWidth="2.8" />
      ))}
    </svg>
  )
}
