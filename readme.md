             ┌─────────────┐
             │   Android   │
             │   App       │
             │(Receives shared images)
             └─────┬───────┘
                   │ Detect Source
                   │ (PhonePe / GPay)
         ┌─────────┴─────────┐
         │                   │
         ▼                   ▼

┌───────────────┐ ┌───────────────┐
│ PhonePe OCR │ │ GPay OCR │
│ Backend (Go) │ │ Backend (Go) │
│ Port 8080 │ │ Port 8081 │
└───────────────┘ └───────────────┘
│ │
▼ ▼
┌───────────────┐ ┌───────────────┐
│ Parse Receipt │ │ Parse Receipt │
│ into JSON │ │ into JSON │
└───────────────┘ └───────────────┘
│ │
└─────────┬─────────┘
▼
┌─────────────┐
│ Android App │
│ Receives │
│ JSON Result │
└─────────────┘
