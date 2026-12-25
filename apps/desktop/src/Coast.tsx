// The illustration is part of the window. SVG scales without a canvas draw loop.
export function Coast({ active }: { active: boolean }) {
  return (
    <svg
      className={active ? "coast active" : "coast"}
      viewBox="0 0 460 146"
      preserveAspectRatio="xMaxYMax meet"
      aria-hidden="true"
    >
      <defs>
        <linearGradient id="sea" x2="0" y2="1">
          <stop stopColor="#c4e6ef" />
          <stop offset="1" stopColor="#dfedf8" />
        </linearGradient>
        <g id="tree">
          <rect
            fill="#967159"
            x="-2.3"
            y="-10"
            width="4.6"
            height="14"
            rx="2"
          />
          <path
            d="M-10-13Q-14-7-6-7H7Q14-7 10-14L4-31Q0-38-4-31Z"
            fill="#5eaaa0"
          />
          <path d="M0-33Q3-33 4-29L10-13Q13-7 6-7H0Z" fill="#439187" />
        </g>
        <g id="house">
          <rect x="-19" y="-31" width="38" height="32" rx="3" fill="#fffcf3" />
          <path
            d="M-21-30L0-48 21-30"
            fill="#fffcf3"
            stroke="#4c7da0"
            strokeWidth="6"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
          <rect x="-11" y="-21" width="10" height="21" rx="2" fill="#d2a577" />
          <rect x="4" y="-22" width="10" height="10" rx="2" fill="#96c8d8" />
        </g>
      </defs>
      <circle cx="352" cy="43" r="27" fill="#f9d593" />
      <path
        fill="#fff"
        opacity=".84"
        d="M48 41a11 11 0 0 1 12-10 17 17 0 0 1 32 0q12-1 14 10ZM245 25a9 9 0 0 1 10-7 13 13 0 0 1 24 0q11-1 13 7Z"
      />
      <path
        fill="#d4e7ed"
        d="M91 108Q154 48 209 77T340 78Q413 47 470 83V146H91Z"
      />
      <path fill="url(#sea)" d="M0 145Q77 91 196 99T460 79V146H0Z" />
      <g stroke="#fff" strokeLinecap="round" strokeWidth="2.6" opacity=".9">
        <path d="M38 138h25m129-6h36m19-18h24m-37 26h13m132-17h37m-130 11h16m133-37h15" />
      </g>
      <g transform="translate(130 108)">
        <ellipse cy="7" rx="72" ry="13" fill="#f6d6a3" />
        <ellipse cy="2" rx="65" ry="12" fill="#9acdb5" />
        <use href="#tree" transform="translate(-40 -2) scale(.9)" />
        <use href="#tree" transform="translate(37 -3) scale(1.3)" />
        <rect x="-26" y="-35" width="51" height="34" rx="5" fill="#486d90" />
        <rect x="-22" y="-31" width="43" height="25" rx="2" fill="#f0f8ff" />
        <path d="M-30-2H30Q30 4 24 4H-24Q-30 4-30-2" fill="#749db9" />
        <circle cy="-18" r="5" fill="#568ac9" />
      </g>
      <g transform="translate(350 92)">
        <ellipse cy="7" rx="68" ry="12" fill="#f3d29e" />
        <ellipse cy="2" rx="63" ry="11" fill="#99ceb4" />
        <use href="#tree" transform="translate(-35 -2) scale(.85)" />
        <use href="#tree" transform="translate(37 -2) scale(1.45)" />
        <use href="#tree" transform="translate(50 3) scale(.75)" />
        <use href="#house" />
      </g>
      <path
        className="route"
        d="M159 78Q230 1 315 53"
        strokeWidth="2.5"
        fill="none"
        strokeDasharray="4 7"
        strokeLinecap="round"
      />
      <g fill="#fff" strokeWidth="3">
        <circle cx="159" cy="78" r="4" stroke="#5488c6" />
        <circle cx="315" cy="53" r="4" stroke="#439187" />
      </g>
    </svg>
  );
}
