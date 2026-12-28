"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import { Canvas, useFrame } from "@react-three/fiber";
import { Line, RoundedBox, Sparkles } from "@react-three/drei";
import { Bloom, EffectComposer } from "@react-three/postprocessing";
import * as THREE from "three";

const ROUTE_CURVES: { start: THREE.Vector3; mid: THREE.Vector3; end: THREE.Vector3; color: string; speed: number }[] = [
  {
    start: new THREE.Vector3(-2.15, 0.82, 0.15),
    mid: new THREE.Vector3(-0.75, 1.35, 0.72),
    end: new THREE.Vector3(0.05, 0.05, 0.12),
    color: "#27C5FF",
    speed: 0.42,
  },
  {
    start: new THREE.Vector3(0.05, 0.05, 0.12),
    mid: new THREE.Vector3(1.15, 0.9, 0.65),
    end: new THREE.Vector3(2.2, 0.25, -0.35),
    color: "#635BFF",
    speed: 0.36,
  },
  {
    start: new THREE.Vector3(0.05, 0.05, 0.12),
    mid: new THREE.Vector3(-0.8, -0.95, 0.55),
    end: new THREE.Vector3(-1.85, -1.05, -0.25),
    color: "#22C58B",
    speed: 0.31,
  },
  {
    start: new THREE.Vector3(0.05, 0.05, 0.12),
    mid: new THREE.Vector3(0.95, -0.9, 0.6),
    end: new THREE.Vector3(1.9, -1.1, 0.25),
    color: "#27C5FF",
    speed: 0.48,
  },
];

function PulsePacket({
  curve,
  color,
  speed,
  offset,
}: {
  curve: THREE.QuadraticBezierCurve3;
  color: string;
  speed: number;
  offset: number;
}) {
  const ref = useRef<THREE.Mesh>(null);

  useFrame((state) => {
    if (!ref.current) return;
    const t = (state.clock.getElapsedTime() * speed + offset) % 1;
    const pos = curve.getPointAt(t);
    ref.current.position.copy(pos);
  });

  return (
    <mesh ref={ref}>
      <sphereGeometry args={[0.065, 16, 16]} />
      <meshStandardMaterial color={color} emissive={color} emissiveIntensity={2.6} />
    </mesh>
  );
}

function GlassLedgerSlab({
  position,
  rotation,
  size,
  accentColor,
}: {
  position: [number, number, number];
  rotation: [number, number, number];
  size: [number, number, number];
  accentColor: string;
}) {
  return (
    <group position={position} rotation={rotation}>
      <RoundedBox args={size} radius={0.11} smoothness={4}>
        <meshPhysicalMaterial
          color="#111A2C"
          roughness={0.22}
          metalness={0.5}
          transparent
          opacity={0.78}
          clearcoat={0.75}
          clearcoatRoughness={0.2}
        />
      </RoundedBox>
      <mesh position={[-size[0] * 0.24, size[1] * 0.18, size[2] * 0.56]}>
        <boxGeometry args={[size[0] * 0.28, size[1] * 0.14, 0.025]} />
        <meshStandardMaterial color={accentColor} emissive={accentColor} emissiveIntensity={1.6} />
      </mesh>
      <mesh position={[0.08, -size[1] * 0.14, size[2] * 0.56]}>
        <boxGeometry args={[size[0] * 0.62, 0.06, 0.02]} />
        <meshStandardMaterial color="#3A4969" emissive="#273452" emissiveIntensity={0.45} />
      </mesh>
    </group>
  );
}

function FinancialTopologyCore() {
  const rootRef = useRef<THREE.Group>(null);
  const hubRef = useRef<THREE.Mesh>(null);

  const builtCurves = useMemo(
    () =>
      ROUTE_CURVES.map((r) => ({
        ...r,
        curve: new THREE.QuadraticBezierCurve3(r.start, r.mid, r.end),
        points: new THREE.QuadraticBezierCurve3(r.start, r.mid, r.end).getPoints(36),
      })),
    [],
  );

  useFrame((state, delta) => {
    const t = state.clock.getElapsedTime();
    if (hubRef.current) {
      hubRef.current.rotation.y += delta * 0.28;
      hubRef.current.rotation.x = Math.sin(t * 0.45) * 0.16;
    }
    if (rootRef.current) {
      const targetX = state.pointer.y * 0.16;
      const targetY = state.pointer.x * 0.24;
      rootRef.current.rotation.x = THREE.MathUtils.lerp(rootRef.current.rotation.x, targetX, 0.05);
      rootRef.current.rotation.y = THREE.MathUtils.lerp(rootRef.current.rotation.y, targetY, 0.05);
      rootRef.current.position.y = Math.sin(t * 0.7) * 0.07;
    }
  });

  return (
    <group ref={rootRef}>
      {/* Central Double-Entry Orchestration Hub */}
      <group position={[0.05, 0.05, 0.12]}>
        <mesh ref={hubRef}>
          <octahedronGeometry args={[0.72, 0]} />
          <meshStandardMaterial
            color="#635BFF"
            emissive="#4038D4"
            emissiveIntensity={0.65}
            metalness={0.7}
            roughness={0.2}
          />
        </mesh>
        <mesh rotation={[Math.PI / 2, 0.25, 0]}>
          <torusGeometry args={[1.15, 0.015, 12, 72]} />
          <meshStandardMaterial color="#27C5FF" emissive="#27C5FF" emissiveIntensity={1.4} />
        </mesh>
      </group>

      {/* Connected Payment Path Curves & Moving Settlement Pulses */}
      {builtCurves.map((route, idx) => (
        <group key={idx}>
          <Line
            points={route.points}
            color={route.color}
            lineWidth={1.35}
            transparent
            opacity={0.48}
          />
          <PulsePacket curve={route.curve} color={route.color} speed={route.speed} offset={idx * 0.23} />
          <mesh position={route.end}>
            <sphereGeometry args={[0.09, 16, 16]} />
            <meshStandardMaterial color={route.color} emissive={route.color} emissiveIntensity={1.2} />
          </mesh>
        </group>
      ))}

      {/* Dimensional Floating Ledger & Vault Slabs */}
      <GlassLedgerSlab
        position={[-2.1, 0.85, 0.1]}
        rotation={[0.14, 0.34, -0.08]}
        size={[1.38, 0.86, 0.07]}
        accentColor="#27C5FF"
      />
      <GlassLedgerSlab
        position={[2.15, 0.25, -0.32]}
        rotation={[-0.1, -0.32, 0.07]}
        size={[1.36, 0.84, 0.07]}
        accentColor="#635BFF"
      />
      <GlassLedgerSlab
        position={[-1.82, -1.05, -0.2]}
        rotation={[-0.12, 0.22, 0.05]}
        size={[1.24, 0.76, 0.06]}
        accentColor="#22C58B"
      />
      <GlassLedgerSlab
        position={[1.86, -1.08, 0.22]}
        rotation={[0.15, -0.24, -0.05]}
        size={[1.24, 0.76, 0.06]}
        accentColor="#27C5FF"
      />

      <Sparkles count={42} scale={6.8} size={1.45} speed={0.22} color="#8B96FF" />
    </group>
  );
}

export function PaynestHeroFallback() {
  return (
    <div className="relative flex h-[400px] w-full items-center justify-center overflow-hidden rounded-2xl border border-[var(--pn-border-strong)] bg-[var(--pn-bg-secondary)] sm:h-[460px]">
      <svg viewBox="0 0 560 400" className="h-full w-full p-6" aria-label="Paynest financial infrastructure topology illustration">
        <defs>
          <radialGradient id="pn-topo-glow" cx="50%" cy="50%" r="50%">
            <stop offset="0%" stopColor="rgba(99,91,255,0.28)" />
            <stop offset="100%" stopColor="rgba(8,11,18,0)" />
          </radialGradient>
        </defs>
        <rect width="560" height="400" fill="url(#pn-topo-glow)" />
        <path d="M120 110 Q220 70 280 200" stroke="#27C5FF" strokeWidth="1.6" strokeDasharray="4 4" fill="none" />
        <path d="M280 200 Q360 110 440 140" stroke="#635BFF" strokeWidth="1.8" fill="none" />
        <path d="M280 200 Q190 290 120 295" stroke="#22C58B" strokeWidth="1.6" fill="none" />
        <path d="M280 200 Q370 295 435 300" stroke="#27C5FF" strokeWidth="1.6" fill="none" />

        <rect x="44" y="68" width="144" height="82" rx="12" fill="#121A29" stroke="rgba(255,255,255,0.16)" />
        <rect x="60" y="86" width="54" height="10" rx="5" fill="#27C5FF" />
        <rect x="60" y="108" width="98" height="8" rx="4" fill="#2B3955" />

        <rect x="372" y="96" width="144" height="82" rx="12" fill="#121A29" stroke="rgba(255,255,255,0.16)" />
        <rect x="388" y="114" width="54" height="10" rx="5" fill="#635BFF" />
        <rect x="388" y="136" width="96" height="8" rx="4" fill="#2B3955" />

        <rect x="52" y="254" width="136" height="76" rx="12" fill="#121A29" stroke="rgba(255,255,255,0.16)" />
        <rect x="68" y="272" width="48" height="10" rx="5" fill="#22C58B" />

        <rect x="368" y="258" width="136" height="76" rx="12" fill="#121A29" stroke="rgba(255,255,255,0.16)" />
        <rect x="384" y="276" width="48" height="10" rx="5" fill="#27C5FF" />

        <polygon points="280,148 326,200 280,252 234,200" fill="#635BFF" fillOpacity="0.88" stroke="#27C5FF" strokeWidth="1.5" />
      </svg>
    </div>
  );
}

export function PaynestHeroCanvas() {
  const containerRef = useRef<HTMLDivElement>(null);
  const [inView, setInView] = useState(true);
  const [canvasReady, setCanvasReady] = useState(false);
  const [reducedMotion, setReducedMotion] = useState(false);
  const [webglReady, setWebglReady] = useState(true);

  useEffect(() => {
    const mq = window.matchMedia("(prefers-reduced-motion: reduce)");
    setReducedMotion(mq.matches);
    const onChange = (e: MediaQueryListEvent) => setReducedMotion(e.matches);
    mq.addEventListener("change", onChange);

    try {
      const probe = document.createElement("canvas");
      const gl = probe.getContext("webgl2") || probe.getContext("webgl");
      if (!gl) setWebglReady(false);
    } catch {
      setWebglReady(false);
    }

    return () => mq.removeEventListener("change", onChange);
  }, []);

  useEffect(() => {
    const el = containerRef.current;
    if (!el || typeof IntersectionObserver === "undefined") return;
    const obs = new IntersectionObserver(
      (entries) => setInView(entries[0]?.isIntersecting ?? true),
      { threshold: 0.05 },
    );
    obs.observe(el);
    return () => obs.disconnect();
  }, []);

  if (reducedMotion || !webglReady) {
    return <PaynestHeroFallback />;
  }

  return (
    <div
      ref={containerRef}
      className="relative h-[400px] w-full overflow-hidden rounded-2xl border border-[var(--pn-border-strong)] bg-[radial-gradient(circle_at_50%_45%,rgba(99,91,255,0.16),rgba(8,11,18,0.96))] sm:h-[460px]"
    >
      <div className="pointer-events-none absolute left-4 top-4 z-10 flex items-center gap-2 rounded-full border border-[var(--pn-border)] bg-[var(--pn-bg-secondary)]/85 px-3 py-1 backdrop-blur-md">
        <span className="h-1.5 w-1.5 rounded-full bg-[var(--pn-success)]" />
        <span className="font-mono text-[10px] tracking-wider text-[var(--pn-text-secondary)]">
          LEDGER TOPOLOGY • DOUBLE-ENTRY
        </span>
      </div>
      {!canvasReady && (
        <div className="pointer-events-none absolute inset-0 z-0">
          <PaynestHeroFallback />
        </div>
      )}
      <Canvas
        dpr={[1, 1.5]}
        camera={{ position: [0, 0.15, 6.2], fov: 44 }}
        frameloop={inView ? "always" : "never"}
        gl={{ antialias: true, powerPreference: "high-performance", alpha: true }}
        onCreated={() => setCanvasReady(true)}
        className={canvasReady ? "opacity-100 transition-opacity duration-300" : "opacity-0"}
      >
        <ambientLight intensity={0.68} />
        <pointLight position={[4.5, 4.5, 5]} intensity={1.9} color="#635BFF" />
        <pointLight position={[-4.5, -2.5, 4]} intensity={1.5} color="#27C5FF" />
        <FinancialTopologyCore />
        <EffectComposer>
          <Bloom mipmapBlur luminanceThreshold={0.95} intensity={0.38} />
        </EffectComposer>
      </Canvas>
    </div>
  );
}
