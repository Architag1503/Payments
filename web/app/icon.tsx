import { ImageResponse } from "next/og";

export const size = { width: 32, height: 32 };
export const contentType = "image/png";

export default function Icon() {
  return new ImageResponse(
    (
      <div
        style={{
          width: "100%",
          height: "100%",
          display: "flex",
          alignItems: "center",
          justifyContent: "center",
          background: "linear-gradient(135deg, #16254A 0%, #070B18 100%)",
          borderRadius: 8,
          border: "1px solid rgba(79,140,255,0.45)",
          color: "#43D9F5",
          fontWeight: 800,
          fontSize: 20,
          fontFamily: "sans-serif",
        }}
      >
        P
      </div>
    ),
    { ...size },
  );
}
